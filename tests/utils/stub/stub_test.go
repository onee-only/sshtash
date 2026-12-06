// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package stub

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/storage/metadata/storetest"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestBuild builds the stub and checks that every fixture is catalogued and
// opens, and that the empty repository really has no HEAD.
func TestBuild(t *testing.T) {
	fs, store, err := Build()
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
		_, headErr := r.HeadRef(t.Context())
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
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	r, err := git.Open(fs, "long-history")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	log, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	commits, err := log.Next(t.Context(), git_util.LongHistoryCommits+1)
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
	if err != nil {
		t.Fatalf("Build: %v", err)
	}
	r, err := git.Open(fs, "long-readme")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	entries, err := r.Tree(t.Context(), "HEAD", "")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	for _, e := range entries {
		if e.Name != "README.md" {
			continue
		}
		content, err := r.Blob(t.Context(), e.Hash, 1<<20)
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

// TestMemStoreWrites checks the in-memory store's writes match the Store
// contract: Create refuses a taken name, Update renames or updates in place
// and refuses a taken or missing name, Delete refuses a missing one.
func TestMemStoreWrites(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	for _, name := range []string{"a", "b"} {
		if err := m.Create(ctx, metadata.Repo{Name: name}); err != nil {
			t.Fatalf("Create(%s): %v", name, err)
		}
	}
	if err := m.Create(ctx, metadata.Repo{Name: "a"}); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("Create(a) again err = %v, want ErrExists", err)
	}
	if err := replace(ctx, m, "a", metadata.Repo{Name: "a", Description: "in place"}); err != nil {
		t.Errorf("Update(a) in place: %v", err)
	}
	if err := replace(ctx, m, "a", metadata.Repo{Name: "b"}); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("Update(a → b) err = %v, want ErrExists", err)
	}
	if err := replace(ctx, m, "missing", metadata.Repo{Name: "c"}); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Update(missing) err = %v, want ErrNotFound", err)
	}
	if err := replace(ctx, m, "a", metadata.Repo{Name: "c"}); err != nil {
		t.Fatalf("Update(a → c): %v", err)
	}
	if _, err := m.Get(ctx, "a"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Get(a) after the rename err = %v, want ErrNotFound", err)
	}
	if err := m.Delete(ctx, "c", ""); err != nil {
		t.Fatalf("Delete(c): %v", err)
	}
	if err := m.Delete(ctx, "c", ""); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Delete(c) again err = %v, want ErrNotFound", err)
	}
}

// TestMemStoreFoldsCase checks a name is one in every case, as in
// BoltStore: found by it, and taken by it.
func TestMemStoreFoldsCase(t *testing.T) {
	ctx := context.Background()
	m := newMemStore()
	if err := m.Create(ctx, metadata.Repo{Name: "Widget"}); err != nil {
		t.Fatal(err)
	}
	if got, err := m.Get(ctx, "widget"); err != nil || got.Name != "Widget" {
		t.Errorf("Get(widget) = %+v, %v", got, err)
	}
	if err := m.Create(ctx, metadata.Repo{Name: "WIDGET"}); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("Create(WIDGET) err = %v, want ErrExists", err)
	}
	if err := replace(ctx, m, "widget", metadata.Repo{Name: "widget"}); err != nil {
		t.Errorf("renaming Widget to widget: %v", err)
	}
	if err := m.Delete(ctx, "WIDGET", ""); err != nil {
		t.Errorf("Delete(WIDGET): %v", err)
	}
}

// replace has s modify the repository named name to be r, whatever it was.
func replace(ctx context.Context, s metadata.Store, name string, r metadata.Repo) error {
	_, err := s.Modify(ctx, name, func(metadata.Repo) (metadata.Repo, error) { return r, nil })
	return err
}

// TestMemStore checks the stub's store keeps the Store contract, as
// BoltStore does.
func TestMemStore(t *testing.T) {
	storetest.Run(t, func(*testing.T) metadata.Store { return newMemStore() })
}
