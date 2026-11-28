// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package storage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/cmd/sshtash/storage"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
)

// TestOnDisk checks a repository created under a data directory is there
// after reopening it: in the catalog, and stored under repos/.
func TestOnDisk(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data") // not there yet
	st, err := storage.Open(data)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	repo, err := repos.New(metadata.NewService(st.Store), git.NewPool(st.FS, 0)).Create(t.Context(), repos.Change{Name: "team-kept", Description: "Kept."})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "repos", repo.Path, "HEAD")); err != nil {
		t.Errorf("not stored under repos/: %v", err)
	}

	st, err = storage.Open(data)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	got, err := st.Store.Get(t.Context(), "team-kept")
	if err != nil || got.Path != repo.Path || got.Description != "Kept." {
		t.Fatalf("after reopening the catalog has %+v, %v", got, err)
	}
	if _, err := git.Open(st.FS, got.Path); err != nil {
		t.Errorf("Open after reopening: %v", err)
	}
}

// TestLocked checks a data directory another sshtash has open is refused,
// rather than waited for.
func TestLocked(t *testing.T) {
	data := t.TempDir()
	st, err := storage.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if again, err := storage.Open(data); err == nil {
		_ = again.Close()
		t.Error("opened a data directory already open")
	}
}

// TestStub checks no data directory serves the in-memory fixtures.
func TestStub(t *testing.T) {
	st, err := storage.Open("")
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Errorf("Close: %v", err)
	}
	if repos, err := st.Store.List(t.Context(), metadata.ListOptions{}); err != nil || len(repos) == 0 {
		t.Errorf("List = %d repositories, %v; want the fixtures", len(repos), err)
	}
}
