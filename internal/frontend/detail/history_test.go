// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"math"
	"sync"
	"sync/atomic"
	"testing"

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
	head, err := r.Commit(context.Background(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	return &countingGit{Repository: r}, head.Hash
}

// wantPage is page p of size commits, cut from one full walk of the history.
func wantPage(t *testing.T, r *git.Repository, rev string, p, size int) ([]git.Commit, bool) {
	t.Helper()
	walk, err := r.Log(context.Background(), rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	defer walk.Close()
	all, err := walk.Next(context.Background(), math.MaxInt)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	start := min(p*size, len(all))
	end := min(start+size, len(all))
	return all[start:end], len(all) > end
}

func checkPage(t *testing.T, h *historyPager, ref *git.Repository, p, size int) {
	t.Helper()
	got, gotNext, err := h.page(context.Background(), p, size)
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
	h := newHistoryPager(g, rev)

	for _, p := range []int{0, 1, 2, 1, 0, 2} {
		checkPage(t, h, ref, p, 1)
	}
	if got, _, err := h.page(context.Background(), 9, 1); err != nil || len(got) != 0 {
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
	h := newHistoryPager(g, rev)
	h.limit = 2

	checkPage(t, h, ref, 0, 1) // needs 2 commits: cached
	checkPage(t, h, ref, 0, 1) // again, from the cache
	checkPage(t, h, ref, 2, 1) // needs 4: past the cache, read on
	if n := g.walks.Load(); n != 1 {
		t.Errorf("paging forward opened %d walks, want 1", n)
	}
	if got, next, err := h.page(context.Background(), 9, 1); err != nil || len(got) != 0 || next {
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
	head, err := r.Commit(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	g := &countingGit{Repository: r}
	h := newHistoryPager(g, head.Hash)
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
	h := newHistoryPager(g, rev)

	var wg sync.WaitGroup
	errs := make(chan error, 8)
	for i := range 8 {
		wg.Go(func() {
			if _, _, err := h.page(context.Background(), i%4, 1); err != nil {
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
