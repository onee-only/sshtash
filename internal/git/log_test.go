// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func TestLogMostRecentFirst(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	commits, err := r.Log("HEAD", 0)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}

	// LinearHistory commits, oldest to newest: initial commit, add main,
	// expand readme, print greeting. Log returns them newest first.
	want := []string{"print greeting", "expand readme", "add main", "initial commit"}
	if len(commits) != len(want) {
		t.Fatalf("Log: got %d commits, want %d", len(commits), len(want))
	}
	for i, w := range want {
		if commits[i].Subject != w {
			t.Errorf("commit %d = %q, want %q", i, commits[i].Subject, w)
		}
	}
}

func TestLogLimit(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	commits, err := r.Log("HEAD", 2)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	if len(commits) != 2 {
		t.Fatalf("Log(limit 2): got %d commits, want 2", len(commits))
	}
	if commits[0].Subject != "print greeting" || commits[1].Subject != "expand readme" {
		t.Errorf("Log(limit 2) = [%q, %q], want [print greeting, expand readme]",
			commits[0].Subject, commits[1].Subject)
	}
}

func TestLogUnknownRevision(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := r.Log("nope", 0); !errors.Is(err, ErrResolve) {
		t.Errorf("Log(unknown) error = %v, want ErrResolve", err)
	}
}
