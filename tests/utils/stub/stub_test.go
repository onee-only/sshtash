// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package stub

import (
	"context"
	"errors"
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
