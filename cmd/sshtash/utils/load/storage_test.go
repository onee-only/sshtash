// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package load_test

import (
	"errors"
	"os"
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// TestOnDisk checks a repository created under a data directory is there
// after reopening it: in the catalog, and stored under repos/.
func TestOnDisk(t *testing.T) {
	data := filepath.Join(t.TempDir(), "data") // not there yet
	st, err := load.Open(data)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	repo, err := repos.New(metadata.NewService(st.Store), git.NewPool(st.Repos(), git.Limits{})).Create(t.Context(), repos.Change{Name: "team-kept", Description: "Kept."})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := st.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
	if _, err := os.Stat(filepath.Join(data, "repos", repo.Path, "HEAD")); err != nil {
		t.Errorf("not stored under repos/: %v", err)
	}

	st, err = load.Open(data)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = st.Close() })
	got, err := st.Store.Get(t.Context(), "team-kept")
	if err != nil || got.Path != repo.Path || got.Description != "Kept." {
		t.Fatalf("after reopening the catalog has %+v, %v", got, err)
	}
	if _, err := git.Open(st.Repos(), got.Path); err != nil {
		t.Errorf("Open after reopening: %v", err)
	}
}

// TestLocked checks a data directory another sshtash has open is refused,
// rather than waited for.
func TestLocked(t *testing.T) {
	data := t.TempDir()
	st, err := load.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = st.Close() })
	if again, err := load.Open(data); err == nil {
		_ = again.Close()
		t.Error("opened a data directory already open")
	}
}

// TestNoData checks no data directory is refused: nothing is served from
// anywhere else.
func TestNoData(t *testing.T) {
	if st, err := load.Open(""); !errors.Is(err, load.ErrNoData) {
		_ = st.Close()
		t.Errorf("Open(\"\") = %v, want ErrNoData", err)
	}
}
