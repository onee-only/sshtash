// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package storage_test

import (
	"os"
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/internal/storage"
)

// TestOpen checks a data directory is made with its repos/, hands out a
// database and a directory under it, each by name, and one database to one
// opener at a time; and that Close leaves it.
func TestOpen(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "data") // not there yet
	st, err := storage.Open(dir)
	if err != nil {
		t.Fatal(err)
	}
	if fi, err := os.Stat(filepath.Join(dir, "repos")); err != nil || !fi.IsDir() {
		t.Errorf("repos/: %v", err)
	}
	if err := st.Repos().MkdirAll("a.git", 0o750); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(filepath.Join(dir, "repos", "a.git")); err != nil {
		t.Errorf("Repos is not repos/: %v", err)
	}

	db, err := st.DB("things")
	if err != nil {
		t.Fatal(err)
	}
	if db.Path() != filepath.Join(dir, "things.db") {
		t.Errorf("DB at %s", db.Path())
	}
	if again, err := st.DB("things"); err == nil {
		_ = again.Close()
		t.Error("opened a database already open")
	}
	_ = db.Close()

	sub, err := st.Dir("plugins/x")
	if err != nil || sub != filepath.Join(dir, "plugins", "x") {
		t.Errorf("Dir = %s, %v", sub, err)
	}
	if fi, err := os.Stat(sub); err != nil || !fi.IsDir() {
		t.Errorf("Dir not made: %v", err)
	}

	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Errorf("Close removed the data directory: %v", err)
	}
	if _, err := storage.Open(""); err == nil {
		t.Error("opened no directory")
	}
}

// TestTemp checks a temporary data directory is gone once closed.
func TestTemp(t *testing.T) {
	st, err := storage.Temp()
	if err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(st.Path()); !os.IsNotExist(err) {
		t.Errorf("left %s: %v", st.Path(), err)
	}
}
