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
	git_util.InitRepo(t, fs, "repo", "a commit", when)

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if r.IsBare() {
		t.Error("IsBare() = true, want false")
	}

	c := r.Head()
	if c == nil {
		t.Fatal("Head() = nil, want a commit")
	}
	if c.Subject != "a commit" {
		t.Errorf("Subject = %q, want %q", c.Subject, "a commit")
	}
	if !c.When.When.Equal(when) {
		t.Errorf("When = %v, want %v", c.When.When, when)
	}
	if c.Hash == "" {
		t.Error("Hash is empty")
	}
}

func TestOpenBare(t *testing.T) {
	fs := memfs.New()
	git_util.InitBareRepo(t, fs, "service.git")

	r, err := Open(fs, "service.git")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if !r.IsBare() {
		t.Error("IsBare() = false, want true")
	}
}

func TestHeadEmptyRepo(t *testing.T) {
	fs := memfs.New()
	git_util.InitEmptyRepo(t, fs, "empty")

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
