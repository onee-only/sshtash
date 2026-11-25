// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"io"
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

func (c *countingGit) Log(rev string) (*git.LogIter, error) {
	c.walks.Add(1)
	return c.Repository.Log(rev)
}

// openMerged opens the Merged fixture (a history with a merge) and returns it
// with its HEAD commit hash.
func openMerged(t *testing.T) (*countingGit, string) {
	t.Helper()
	fs := memfs.New()
	if err := git_util.Merged(fs, "repo"); err != nil {
		if errors.Is(err, git_util.ErrGitUnavailable) {
			t.Skip(err)
		}
		t.Fatalf("Merged: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	head, err := r.Commit("HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	return &countingGit{Repository: r}, head.Hash
}

// wantPage is page p of size commits, cut from one full walk of the history.
func wantPage(t *testing.T, r *git.Repository, rev string, p, size int) ([]git.Commit, bool) {
	t.Helper()
	walk, err := r.Log(rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	var all []git.Commit
	for {
		c, err := walk.NextOne()
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		all = append(all, c)
	}
	start := min(p*size, len(all))
	end := min(start+size, len(all))
	return all[start:end], len(all) > end
}

func checkPage(t *testing.T, h *historyPager, ref *git.Repository, p, size int) {
	t.Helper()
	got, gotNext, err := h.page(p, size)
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
	if got, _, err := h.page(9, 1); err != nil || len(got) != 0 {
		t.Errorf("page past the end = %d commits, %v; want none", len(got), err)
	}
	if n := g.walks.Load(); n != 1 {
		t.Errorf("opened %d walks, want 1", n)
	}
}

// TestPagerFallsBackPastCache shrinks the cache so later pages exceed it, and
// checks those pages are still correct, served by a walk of their own.
func TestPagerFallsBackPastCache(t *testing.T) {
	g, rev := openMerged(t)
	ref := g.Repository
	h := newHistoryPager(g, rev)
	h.limit = 2

	checkPage(t, h, ref, 0, 1) // needs 2 commits: cached
	checkPage(t, h, ref, 0, 1) // again, from the cache
	if n := g.walks.Load(); n != 1 {
		t.Fatalf("cached pages opened %d walks, want 1", n)
	}
	checkPage(t, h, ref, 2, 1) // needs 4: past the cache
	if n := g.walks.Load(); n != 2 {
		t.Errorf("page past the cache: %d walks in total, want 2", n)
	}
	if got, next, err := h.page(9, 1); err != nil || len(got) != 0 || next {
		t.Errorf("uncached page past the end = %d commits, hasNext %v, %v; want none", len(got), next, err)
	}
	if len(h.commits) > h.limit {
		t.Errorf("cache holds %d commits, limit %d", len(h.commits), h.limit)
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
			if _, _, err := h.page(i%4, 1); err != nil {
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
