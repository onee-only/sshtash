// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func openLinear(t *testing.T) *Repository {
	t.Helper()
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r
}

// readAll drains it one commit at a time, failing the test on an error.
func readAll(t *testing.T, it *LogIter) []Commit {
	t.Helper()
	var commits []Commit
	for {
		c, err := it.Next(t.Context(), 1)
		if err != nil {
			t.Fatalf("Next: %v", err)
		}
		if len(c) == 0 {
			return commits
		}
		commits = append(commits, c...)
	}
}

func TestLogMostRecentFirst(t *testing.T) {
	r := openLinear(t)
	it, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	got := subjects(readAll(t, it))

	// LinearHistory commits, oldest to newest: initial commit, add main,
	// expand readme, print greeting. Log yields them newest first.
	want := []string{"print greeting", "expand readme", "add main", "initial commit"}
	if len(got) != len(want) {
		t.Fatalf("Log = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Log = %v, want %v", got, want)
		}
	}

	// Exhausted: nothing again, not a restart.
	if more, err := it.Next(t.Context(), 1); err != nil || len(more) != 0 {
		t.Errorf("Next after the end = %v, %v; want none", subjects(more), err)
	}
}

func TestLogUnknownRevision(t *testing.T) {
	r := openLinear(t)
	if _, err := r.Log(t.Context(), "nope"); !errors.Is(err, ErrResolve) {
		t.Errorf("Log(unknown) error = %v, want ErrResolve", err)
	}
}

func TestLogClose(t *testing.T) {
	r := openLinear(t)
	it, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if _, err := it.Next(t.Context(), 1); err != nil {
		t.Fatalf("Next: %v", err)
	}
	it.Close()
	it.Close() // idempotent
	if more, err := it.Next(t.Context(), 1); err != nil || len(more) != 0 {
		t.Errorf("Next after Close = %v, %v; want none", subjects(more), err)
	}
	if n, err := it.Skip(t.Context(), 1); err != nil || n != 0 {
		t.Errorf("Skip after Close = %d, %v; want 0", n, err)
	}
}

// TestLogBatches reads the linear history with Next and Skip and checks the
// counts that report the end.
func TestLogBatches(t *testing.T) {
	r := openLinear(t)
	it, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}

	first, err := it.Next(t.Context(), 2)
	if err != nil || len(first) != 2 || first[0].Subject != "print greeting" || first[1].Subject != "expand readme" {
		t.Fatalf("Next(2) = %v, %v; want [print greeting, expand readme]", subjects(first), err)
	}
	if n, err := it.Skip(t.Context(), 1); err != nil || n != 1 {
		t.Fatalf("Skip(1) = %d, %v; want 1", n, err)
	}
	rest, err := it.Next(t.Context(), 5) // only "initial commit" is left
	if err != nil || len(rest) != 1 || rest[0].Subject != "initial commit" {
		t.Fatalf("Next(5) = %v, %v; want [initial commit]", subjects(rest), err)
	}
	if more, err := it.Next(t.Context(), 5); err != nil || len(more) != 0 {
		t.Errorf("Next after the end = %v, %v; want none", subjects(more), err)
	}
	if n, err := it.Skip(t.Context(), 5); err != nil || n != 0 {
		t.Errorf("Skip after the end = %d, %v; want 0", n, err)
	}

	// Skip stops short at the end, and reports how far it got.
	it, err = r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if n, err := it.Skip(t.Context(), 10); err != nil || n != 4 {
		t.Errorf("Skip(10) over 4 commits = %d, %v; want 4", n, err)
	}
}

// TestLogMergedHistory walks a history with a merge: the merged-in side
// branch's commit must appear once, between the merge's two lines, and
// nothing twice.
func TestLogMergedHistory(t *testing.T) {
	fs := memfs.New()
	if err := git_util.Merged(fs, "repo").Err(); err != nil {
		t.Fatalf("Merged: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	it, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	got := subjects(readAll(t, it))

	// Newest first by committer time; the feature commit sits between the
	// merge's two lines rather than being lost behind the first parent.
	want := []string{"merge feature/login", "move main", "implement login", "base"}
	if len(got) != len(want) {
		t.Fatalf("Log = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("Log = %v, want %v", got, want)
		}
	}
}

// subjects extracts commit subjects for assertions and failure messages.
func subjects(commits []Commit) []string {
	out := make([]string, len(commits))
	for i, c := range commits {
		out[i] = c.Subject
	}
	return out
}
