// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// openBuilt opens the repository a fixture builds.
func openBuilt(t testing.TB, build func(billy.Filesystem, string) *git_util.Builder) *Repository {
	t.Helper()
	fs := memfs.New()
	if err := build(fs, "repo").Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r
}

// subjectOf is the subject of the commit at hash.
func subjectOf(t *testing.T, r *Repository, hash string) string {
	t.Helper()
	c, err := r.Commit(t.Context(), hash)
	if err != nil {
		t.Fatalf("Commit(%s): %v", hash, err)
	}
	return c.Subject
}

func TestBlameHunks(t *testing.T) {
	r := openBuilt(t, git_util.MultiAuthor)
	hunks, err := r.Blame(context.Background(), "HEAD", "poem.txt")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	want := []struct {
		start, count int
		subject      string
		author       string
	}{
		{0, 1, "alice writes the poem", "Alice"},
		{1, 1, "bob edits line two", "Bob"},
		{2, 1, "alice writes the poem", "Alice"},
		{3, 1, "alice appends line four", "Alice"},
	}
	if len(hunks) != len(want) {
		t.Fatalf("Blame = %+v, want %d hunks", hunks, len(want))
	}
	for i, w := range want {
		h := hunks[i]
		if h.Start != w.start || h.Count != w.count || h.Author != w.author || subjectOf(t, r, h.Commit) != w.subject {
			t.Errorf("hunk %d = %+v (%q), want %+v", i, h, subjectOf(t, r, h.Commit), w)
		}
		if h.When.IsZero() {
			t.Errorf("hunk %d has no date", i)
		}
	}
}

func TestBlameGroupsLines(t *testing.T) {
	r := openLinear(t)
	hunks, err := r.Blame(context.Background(), "HEAD", "main.go")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	// "package main" and the blank line come from "add main"; the body was
	// rewritten by "print greeting".
	if len(hunks) != 2 || hunks[0].Start != 0 || hunks[0].Count != 2 || hunks[1].Start != 2 || hunks[1].Count != 3 {
		t.Fatalf("Blame = %+v, want lines 0-1 and 2-4", hunks)
	}
	if s := subjectOf(t, r, hunks[0].Commit); s != "add main" {
		t.Errorf("first hunk from %q, want add main", s)
	}
	if s := subjectOf(t, r, hunks[1].Commit); s != "print greeting" {
		t.Errorf("second hunk from %q, want print greeting", s)
	}
}

func TestBlameThroughMerge(t *testing.T) {
	r := openBuilt(t, git_util.Merged)
	hunks, err := r.Blame(context.Background(), "HEAD", "login.go")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	// The merge brings login.go in unchanged from the feature branch.
	if len(hunks) != 1 || subjectOf(t, r, hunks[0].Commit) != "implement login" {
		t.Fatalf("Blame = %+v, want one hunk from implement login", hunks)
	}
}

func TestBlameAtOlderRevision(t *testing.T) {
	r := openBuilt(t, git_util.MultiAuthor)
	hunks, err := r.Blame(context.Background(), "HEAD~2", "poem.txt")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	if len(hunks) != 1 || hunks[0].Count != 3 || hunks[0].Author != "Alice" {
		t.Fatalf("Blame = %+v, want all three lines from Alice", hunks)
	}
}

func TestBlameErrors(t *testing.T) {
	r := openLinear(t)
	ctx := context.Background()
	if _, err := r.Blame(ctx, "HEAD", "nope.txt"); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("missing file: err = %v, want ErrPathNotFound", err)
	}
	if _, err := r.Blame(ctx, "no-such-ref", "main.go"); !errors.Is(err, ErrResolve) {
		t.Errorf("bad revision: err = %v, want ErrResolve", err)
	}
	cancelled, cancel := context.WithCancel(ctx)
	cancel()
	if _, err := r.Blame(cancelled, "HEAD", "main.go"); !errors.Is(err, context.Canceled) {
		t.Errorf("cancelled: err = %v, want context.Canceled", err)
	}
}

func TestBlameCached(t *testing.T) {
	r := openLinear(t)
	first, err := r.Blame(context.Background(), "HEAD", "main.go")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	// A cached blame is returned even to a caller that has given up, since
	// it costs nothing.
	cancelled, cancel := context.WithCancel(context.Background())
	cancel()
	again, err := r.Blame(cancelled, "HEAD", "main.go")
	if err != nil || &again[0] != &first[0] {
		t.Fatalf("second Blame = %p, %v; want the cached %p", again, err, first)
	}
}

func TestLRUEvicts(t *testing.T) {
	c := newLRU[[]BlameHunk](blameCacheSize)
	for i := range blameCacheSize + 1 {
		c.put(string(rune('a'+i)), []BlameHunk{{Count: i}})
	}
	if _, ok := c.get("a"); ok {
		t.Error("oldest entry still cached past the limit")
	}
	if len(c.entries) != blameCacheSize || len(c.order) != blameCacheSize {
		t.Errorf("cache holds %d/%d entries, want %d", len(c.entries), len(c.order), blameCacheSize)
	}

	// Using an entry keeps it: "b" is now the most recent, so "c" goes next.
	c.get("b")
	c.put("z", nil)
	if _, ok := c.get("b"); !ok {
		t.Error("recently used entry evicted")
	}
	if _, ok := c.get("c"); ok {
		t.Error("least recently used entry kept")
	}
}

// TestWeightedLRU checks a cache with a budget keeps what fits it, most
// recent first, and nothing costing more than all of it.
func TestWeightedLRU(t *testing.T) {
	c := newWeightedLRU(10, func(s string) int { return len(s) })
	c.put("a", "aaaa")
	c.put("b", "bbbb")
	c.get("a")
	c.put("c", "cccc") // 12 > 10: b, the least recent, goes
	if _, ok := c.get("b"); ok {
		t.Error("b kept past the budget")
	}
	for _, k := range []string{"a", "c"} {
		if _, ok := c.get(k); !ok {
			t.Errorf("%s not kept", k)
		}
	}
	c.put("huge", "hhhhhhhhhhh")
	if _, ok := c.get("huge"); ok || c.used != 8 {
		t.Errorf("a value over the budget: kept %v, %d used; want it not kept, 8 used", ok, c.used)
	}
	if d := (FileDiff{Hunks: []Hunk{{Lines: []DiffLine{{Text: "0123456789"}}}}}); d.size() <= 10 {
		t.Errorf("a diff of 10 bytes of text costs %d", d.size())
	}
}
