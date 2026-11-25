// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package stub

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/git"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestBuild builds the stub and checks that every fixture is catalogued and
// opens, and that the empty repository really has no HEAD.
func TestBuild(t *testing.T) {
	fs, store, err := Build()
	if errors.Is(err, git_util.ErrGitUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	for _, f := range fixtures {
		repo, err := store.Get(context.Background(), f.name)
		if err != nil {
			t.Errorf("Get(%q): %v", f.name, err)
			continue
		}
		if repo.Description == "" {
			t.Errorf("%s has no description", f.name)
		}
		r, err := git.Open(fs, repo.Path)
		if err != nil {
			t.Errorf("Open(%q): %v", repo.Path, err)
			continue
		}
		_, headErr := r.HeadRef()
		switch {
		case f.name == "empty":
			if !errors.Is(headErr, git.ErrNoHead) {
				t.Errorf("empty: HeadRef error = %v, want ErrNoHead", headErr)
			}
			if !repo.LastUpdate.IsZero() {
				t.Errorf("empty: LastUpdate = %v, want zero", repo.LastUpdate)
			}
		case headErr != nil:
			t.Errorf("%s: HeadRef: %v", f.name, headErr)
		}
	}

	if _, err := store.Get(context.Background(), "empty"); err != nil {
		t.Errorf("the empty repository is not in the stub: %v", err)
	}
}

// TestLongHistory checks that the long-history repository holds
// LongHistoryCommits commits.
func TestLongHistory(t *testing.T) {
	fs, _, err := Build()
	if errors.Is(err, git_util.ErrGitUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	r, err := git.Open(fs, "long-history")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	log, err := r.Log("HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	commits, err := log.Next(git_util.LongHistoryCommits + 1)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	if len(commits) != git_util.LongHistoryCommits {
		t.Errorf("long-history has %d commits, want %d", len(commits), git_util.LongHistoryCommits)
	}
}

// TestLongReadme checks that the long-readme repository's README is the long
// one, committed whole.
func TestLongReadme(t *testing.T) {
	fs, _, err := Build()
	if errors.Is(err, git_util.ErrGitUnavailable) {
		t.Skip(err)
	}
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	r, err := git.Open(fs, "long-readme")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	entries, err := r.Tree("HEAD", "")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	for _, e := range entries {
		if e.Name != "README.md" {
			continue
		}
		content, err := r.Blob(e.Hash, 1<<20)
		if err != nil {
			t.Fatalf("Blob: %v", err)
		}
		if lines := strings.Count(string(content), "\n"); lines < 300 {
			t.Errorf("README.md has %d lines, want at least 300", lines)
		}
		return
	}
	t.Fatal("long-readme has no README.md")
}
