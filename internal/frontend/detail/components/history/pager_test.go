// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package history

import (
	"context"
	"errors"
	"math"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// countingGit counts the history walks the pager opens.
type countingGit struct {
	*git.Repository
	walks atomic.Int32
}

func (c *countingGit) Log(ctx context.Context, rev string) (*git.LogIter, error) {
	c.walks.Add(1)
	return c.Repository.Log(ctx, rev)
}

// openMerged opens the Merged fixture (a history with a merge) and returns it
// with its HEAD commit hash.
func openMerged(t *testing.T) (*countingGit, string) {
	t.Helper()
	fs := memfs.New()
	if err := git_util.Merged(fs, "repo").Err(); err != nil {
		t.Fatalf("Merged: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	return &countingGit{Repository: r}, head.Hash
}

// wantPage is page p of size commits, cut from one full walk of the history.
func wantPage(t *testing.T, r *git.Repository, rev string, p, size int) ([]git.Commit, bool) {
	t.Helper()
	walk, err := r.Log(t.Context(), rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	defer walk.Close()
	all, err := walk.Next(t.Context(), math.MaxInt)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	start := min(p*size, len(all))
	end := min(start+size, len(all))
	return all[start:end], len(all) > end
}

func checkPage(t *testing.T, h *pager, ref *git.Repository, p, size int) {
	t.Helper()
	got, gotNext, err := h.Page(t.Context(), p, size)
	if err != nil {
		t.Fatalf("page(%d): %v", p, err)
	}
	want, wantNext := wantPage(t, ref, h.rev, p, size)
	if gotNext != wantNext || len(got) != len(want) {
		t.Fatalf("page(%d) = %d commits, hasNext %v; want %d, %v", p, len(got), gotNext, len(want), wantNext)
	}
	for i := range want {
		if got[i].Hash != want[i].Hash {
			t.Fatalf("page(%d)[%d] = %q, want %q", p, i, got[i].Subject, want[i].Subject)
		}
	}
}

// TestPagerWalksOnce pages forward to the end and back again over a merge
// history: every page must match the full walk, and the whole session must
// open just one walk.
func TestPagerWalksOnce(t *testing.T) {
	g, rev := openMerged(t)
	ref := g.Repository
	h := newPager(g, rev)

	for _, p := range []int{0, 1, 2, 1, 0, 2} {
		checkPage(t, h, ref, p, 1)
	}
	if got, _, err := h.Page(t.Context(), 9, 1); err != nil || len(got) != 0 {
		t.Errorf("page past the end = %d commits, %v; want none", len(got), err)
	}
	if n := g.walks.Load(); n != 1 {
		t.Errorf("opened %d walks, want 1", n)
	}
}

// TestPagerPastCache shrinks the cache so later pages exceed it, and checks
// those pages are still correct and read by the same walk, with the cache
// held to its limit.
func TestPagerPastCache(t *testing.T) {
	g, rev := openMerged(t)
	ref := g.Repository
	h := newPager(g, rev)
	h.limit = 2

	checkPage(t, h, ref, 0, 1) // needs 2 commits: cached
	checkPage(t, h, ref, 0, 1) // again, from the cache
	checkPage(t, h, ref, 2, 1) // needs 4: past the cache, read on
	if n := g.walks.Load(); n != 1 {
		t.Errorf("paging forward opened %d walks, want 1", n)
	}
	if got, next, err := h.Page(t.Context(), 9, 1); err != nil || len(got) != 0 || next {
		t.Errorf("page past the end = %d commits, hasNext %v, %v; want none", len(got), next, err)
	}
	if len(h.window) > h.limit {
		t.Errorf("cache holds %d commits, limit %d", len(h.window), h.limit)
	}
}

// TestPagerLongHistory pages through a history much longer than the cache,
// forward to the end and back again: every page must match the full walk, the
// cache must stay within its limit, paging forward must read the history once,
// and paging back must walk again only once per cacheful of pages.
func TestPagerLongHistory(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LongHistory(fs, "repo").Err(); err != nil {
		t.Fatal(err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	g := &countingGit{Repository: r}
	h := newPager(g, head.Hash)
	const size, limit = 7, 30
	h.limit = limit
	pages := (git_util.LongHistoryCommits + size - 1) / size

	for p := range pages {
		checkPage(t, h, r, p, size)
		if len(h.window) > limit {
			t.Fatalf("page %d: cache holds %d commits, limit %d", p, len(h.window), limit)
		}
	}
	if n := g.walks.Load(); n != 1 {
		t.Errorf("paging forward opened %d walks, want 1", n)
	}
	for p := pages - 1; p >= 0; p-- {
		checkPage(t, h, r, p, size)
	}
	// Each walk back leaves a window of limit commits ending at its page,
	// which serves the limit/size-1 pages before it.
	perWalk := limit/size - 1
	if n, most := int(g.walks.Load())-1, (pages+perWalk-1)/perWalk; n > most {
		t.Errorf("paging back opened %d walks, want at most %d", n, most)
	}
}

// TestPagerConcurrentPages loads pages from several goroutines at once, as
// overlapping tea.Cmds would; run with -race.
func TestPagerConcurrentPages(t *testing.T) {
	g, rev := openMerged(t)
	h := newPager(g, rev)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			if _, _, err := h.Page(t.Context(), i%4, 1); err != nil {
				errs <- err
			}
		})
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Errorf("page: %v", err)
	}
	// The cache built by single-commit pages serves other page sizes too.
	for p := range 2 {
		checkPage(t, h, g.Repository, p, 2)
	}
}

func TestPagerClose(t *testing.T) {
	g, rev := openMerged(t)
	h := newPager(g, rev)
	checkPage(t, h, g.Repository, 0, 1)

	h.Close()
	if h.walk != nil {
		t.Error("Close left the walk open")
	}
	if _, _, err := h.Page(t.Context(), 0, 1); !errors.Is(err, errClosed) {
		t.Errorf("Page after Close = %v, want errClosed", err)
	}
	h.Close() // again, harmlessly
}

// stalledLog is a repository whose first walk waits to start until released.
type stalledLog struct {
	*git.Repository
	started, release chan struct{}
}

func (s *stalledLog) Log(ctx context.Context, rev string) (*git.LogIter, error) {
	close(s.started)
	<-s.release
	return s.Repository.Log(ctx, rev)
}

// TestPagerCloseWhileReading closes a pager while a page is being read: Close
// must not wait for it, and the read closes the walk once it is done.
func TestPagerCloseWhileReading(t *testing.T) {
	g, rev := openMerged(t)
	s := &stalledLog{Repository: g.Repository, started: make(chan struct{}), release: make(chan struct{})}
	h := newPager(s, rev)

	read := make(chan error, 1)
	go func() {
		_, _, err := h.Page(t.Context(), 0, 1)
		read <- err
	}()
	<-s.started

	closed := make(chan struct{})
	go func() { h.Close(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Fatal("Close waited for the page being read")
	}

	close(s.release)
	if err := <-read; err != nil {
		t.Errorf("the page being read failed: %v", err)
	}
	h.mu.Lock()
	defer h.mu.Unlock()
	if h.walk != nil {
		t.Error("the walk was left open after the read")
	}
}

// BenchmarkPager pages through a history far longer than the cache,
// forward and then back, the way a user holding a paging key would.
func BenchmarkPager(b *testing.B) {
	fs := memfs.New()
	if err := git_util.LongHistory(fs, "repo").Err(); err != nil {
		b.Fatal(err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		b.Fatal(err)
	}
	head, err := r.Commit(b.Context(), "HEAD")
	if err != nil {
		b.Fatal(err)
	}
	const size = 5
	pages := git_util.LongHistoryCommits / size
	for b.Loop() {
		h := newPager(r, head.Hash)
		h.limit = 20 // a cache much shorter than the history
		for p := range pages {
			if _, _, err := h.Page(b.Context(), p, size); err != nil {
				b.Fatal(err)
			}
		}
		for p := pages - 1; p >= 0; p-- {
			if _, _, err := h.Page(b.Context(), p, size); err != nil {
				b.Fatal(err)
			}
		}
	}
}
