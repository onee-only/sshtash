// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// openFileTree builds the FileTree fixture and opens it.
func openFileTree(t *testing.T) *Repository {
	t.Helper()
	fs := memfs.New()
	if err := git_util.FileTree(fs, "repo").Err(); err != nil {
		t.Fatalf("FileTree: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r
}

func TestTreeRoot(t *testing.T) {
	r := openFileTree(t)

	entries, err := r.Tree("HEAD", "")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}

	// Directories come first, then files, each group alphabetical. The
	// FileTree root has dirs cmd/, docs/, internal/ and files README.md,
	// go.mod.
	wantOrder := []string{"cmd", "docs", "internal", "README.md", "go.mod"}
	if len(entries) != len(wantOrder) {
		t.Fatalf("Tree root: got %d entries, want %d (%v)", len(entries), len(wantOrder), names(entries))
	}
	for i, want := range wantOrder {
		if entries[i].Name != want {
			t.Errorf("entry %d = %q, want %q (full: %v)", i, entries[i].Name, want, names(entries))
		}
	}

	byName := map[string]TreeEntry{}
	for _, e := range entries {
		byName[e.Name] = e
	}
	if byName["cmd"].Kind != EntryDir {
		t.Errorf("cmd Kind = %d, want EntryDir", byName["cmd"].Kind)
	}
	if byName["README.md"].Kind != EntryFile {
		t.Errorf("README.md Kind = %d, want EntryFile", byName["README.md"].Kind)
	}
	if byName["README.md"].Size <= 0 {
		t.Errorf("README.md Size = %d, want > 0", byName["README.md"].Size)
	}
	if byName["cmd"].Size != 0 {
		t.Errorf("cmd Size = %d, want 0 for a directory", byName["cmd"].Size)
	}
}

func TestTreeSubdir(t *testing.T) {
	r := openFileTree(t)

	entries, err := r.Tree("HEAD", "internal/db")
	if err != nil {
		t.Fatalf("Tree(internal/db): %v", err)
	}

	want := []string{"db.go", "db_test.go"}
	if len(entries) != len(want) {
		t.Fatalf("got %v, want %v", names(entries), want)
	}
	for i, w := range want {
		if entries[i].Name != w {
			t.Errorf("entry %d = %q, want %q", i, entries[i].Name, w)
		}
		if entries[i].Path != "internal/db/"+w {
			t.Errorf("entry %d Path = %q, want %q", i, entries[i].Path, "internal/db/"+w)
		}
	}
}

func TestTreeMissingDir(t *testing.T) {
	r := openFileTree(t)
	if _, err := r.Tree("HEAD", "nope/missing"); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("Tree(missing) error = %v, want ErrPathNotFound", err)
	}
}

func TestBlob(t *testing.T) {
	r := openFileTree(t)

	content, err := r.Blob("HEAD", "README.md")
	if err != nil {
		t.Fatalf("Blob(README.md): %v", err)
	}
	if got := string(content); got != "# tree fixture\n" {
		t.Errorf("Blob(README.md) = %q, want %q", got, "# tree fixture\n")
	}
}

func TestBlobMissing(t *testing.T) {
	r := openFileTree(t)

	if _, err := r.Blob("HEAD", "does/not/exist.txt"); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("Blob(missing) error = %v, want ErrPathNotFound", err)
	}
	// A directory is not a file, so Blob of a directory path is also not found.
	if _, err := r.Blob("HEAD", "internal/db"); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("Blob(dir) error = %v, want ErrPathNotFound", err)
	}
}

// names extracts entry names for failure messages.
func names(entries []TreeEntry) []string {
	out := make([]string, len(entries))
	for i, e := range entries {
		out[i] = e.Name
	}
	return out
}
