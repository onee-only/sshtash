// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"testing"
	"time"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func TestOpenReadsHead(t *testing.T) {
	fs := memfs.New()
	when := time.Date(2026, 3, 4, 12, 0, 0, 0, time.UTC)
	if err := git_util.InitRepo(fs, "repo", "a commit", when); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	c := r.Head()
	if c == nil {
		t.Fatal("Head() = nil, want a commit")
	}
	if c.Subject != "a commit" {
		t.Errorf("Subject = %q, want %q", c.Subject, "a commit")
	}
	if !c.Committer.When.Equal(when) {
		t.Errorf("When = %v, want %v", c.Committer.When, when)
	}
	if c.Hash == "" {
		t.Error("Hash is empty")
	}
}

func TestOpenBare(t *testing.T) {
	fs := memfs.New()
	if err := git_util.InitBareRepo(fs, "service.git"); err != nil {
		t.Fatalf("InitBareRepo: %v", err)
	}

	if _, err := Open(fs, "service.git"); err != nil {
		t.Fatalf("Open: %v", err)
	}
}

// TestIsBare checks the layout detection Open relies on.
func TestIsBare(t *testing.T) {
	fs := memfs.New()
	if err := git_util.InitEmptyRepo(fs, "work"); err != nil {
		t.Fatalf("InitEmptyRepo: %v", err)
	}
	if err := git_util.InitBareRepo(fs, "bare"); err != nil {
		t.Fatalf("InitBareRepo: %v", err)
	}
	for rel, want := range map[string]bool{"work": false, "bare": true} {
		root, err := fs.Chroot(rel)
		if err != nil {
			t.Fatal(err)
		}
		if got := isBare(root); got != want {
			t.Errorf("isBare(%s) = %v, want %v", rel, got, want)
		}
	}
}

func TestHeadEmptyRepo(t *testing.T) {
	fs := memfs.New()
	if err := git_util.InitEmptyRepo(fs, "empty"); err != nil {
		t.Fatalf("InitEmptyRepo: %v", err)
	}

	r, err := Open(fs, "empty")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if c := r.Head(); c != nil {
		t.Errorf("Head() = %+v, want nil for a repo with no commits", c)
	}
}

func TestOpenMissing(t *testing.T) {
	fs := memfs.New()
	if _, err := Open(fs, "nope"); err == nil {
		t.Fatal("Open of a missing repo = nil error, want error")
	}
}
