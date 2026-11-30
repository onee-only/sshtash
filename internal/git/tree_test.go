// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"bytes"
	"context"
	"errors"
	"io"
	"math/rand/v2"
	"slices"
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

	entries, err := r.Tree(t.Context(), "HEAD", "")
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
}

func TestTreeSubdir(t *testing.T) {
	r := openFileTree(t)

	entries, err := r.Tree(t.Context(), "HEAD", "internal/db")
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
	if _, err := r.Tree(t.Context(), "HEAD", "nope/missing"); !errors.Is(err, ErrPathNotFound) {
		t.Errorf("Tree(missing) error = %v, want ErrPathNotFound", err)
	}
}

// entryHash returns the hash of the entry named name directly under dir at
// HEAD, as the Code tab would get it from a listing.
func entryHash(t *testing.T, r *Repository, dir, name string) string {
	t.Helper()
	entries, err := r.Tree(t.Context(), "HEAD", dir)
	if err != nil {
		t.Fatalf("Tree(%q): %v", dir, err)
	}
	for _, e := range entries {
		if e.Name == name {
			return e.Hash
		}
	}
	t.Fatalf("Tree(%q) has no %s: %v", dir, name, names(entries))
	return ""
}

func TestBlob(t *testing.T) {
	r := openFileTree(t)

	content, err := r.Blob(t.Context(), entryHash(t, r, "", "README.md"), 0)
	if err != nil {
		t.Fatalf("Blob(README.md): %v", err)
	}
	if got := string(content); got != "# tree fixture\n" {
		t.Errorf("Blob(README.md) = %q, want %q", got, "# tree fixture\n")
	}
}

func TestBlobNotBlob(t *testing.T) {
	r := openFileTree(t)

	for name, hash := range map[string]string{
		"malformed": "not-a-hash",
		"missing":   "0123456789abcdef0123456789abcdef01234567",
		"directory": entryHash(t, r, "internal", "db"), // a tree, not a blob
	} {
		for _, limit := range []int64{0, 1 << 20} {
			if _, err := r.Blob(t.Context(), hash, limit); !errors.Is(err, ErrNotBlob) {
				t.Errorf("Blob(%s, limit %d) error = %v, want ErrNotBlob", name, limit, err)
			}
		}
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

func TestBlobSizeLimit(t *testing.T) {
	r := openFileTree(t)

	// go.mod is "module example.com/tree\n\ngo 1.27\n" (33 bytes).
	hash := entryHash(t, r, "", "go.mod")
	if _, err := r.Blob(t.Context(), hash, 10); !errors.Is(err, ErrTooLarge) {
		t.Errorf("Blob(go.mod, limit 10) error = %v, want ErrTooLarge", err)
	}
	if content, err := r.Blob(t.Context(), hash, 1024); err != nil || len(content) == 0 {
		t.Errorf("Blob(go.mod, limit 1024) = %d bytes, %v; want content", len(content), err)
	}
}

// TestTreeEntryKinds checks that symlinks and submodules are told apart from
// regular files, and that a symlink's blob is its target.
func TestTreeEntryKinds(t *testing.T) {
	fs := memfs.New()
	if err := git_util.FileKinds(fs, "repo").Err(); err != nil {
		t.Fatalf("FileKinds: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	root, err := r.Tree(t.Context(), "HEAD", "")
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	vendor, err := r.Tree(t.Context(), "HEAD", "vendor")
	if err != nil {
		t.Fatalf("Tree(vendor): %v", err)
	}
	byPath := map[string]TreeEntry{}
	for _, e := range append(root, vendor...) {
		byPath[e.Path] = e
	}

	for path, want := range map[string]EntryKind{
		"src":        EntryDir,
		"crlf.txt":   EntryFile,
		"link":       EntrySymlink,
		"vendor/lib": EntrySubmodule,
	} {
		if got := byPath[path].Kind; got != want {
			t.Errorf("%s Kind = %d, want %d", path, got, want)
		}
	}

	if got := byPath["vendor/lib"].Hash; got != git_util.FileKindsSubmoduleCommit {
		t.Errorf("submodule Hash = %s, want %s", got, git_util.FileKindsSubmoduleCommit)
	}
	target, err := r.Blob(t.Context(), byPath["link"].Hash, 0)
	if err != nil {
		t.Fatalf("Blob(link): %v", err)
	}
	if string(target) != "src/main.go" {
		t.Errorf("symlink target = %q, want %q", target, "src/main.go")
	}
}

// laterCtx is a context that is done from its after+1th Err on: one that
// ends while the work it is given is under way.
type laterCtx struct {
	context.Context
	after int
	calls *int
}

func (c laterCtx) Err() error {
	*c.calls++
	if *c.calls > c.after {
		return context.Canceled
	}
	return nil
}

// TestBlobCancelledWhileRead checks a read stops once its context is done,
// with a size limit as without.
func TestBlobCancelledWhileRead(t *testing.T) {
	r := openFileTree(t)
	hash := entryHash(t, r, "", "go.mod")
	for _, limit := range []int64{0, 1024} {
		ctx := laterCtx{Context: t.Context(), after: 1, calls: new(int)}
		if _, err := r.Blob(ctx, hash, limit); !errors.Is(err, context.Canceled) {
			t.Errorf("limit %d: Blob = %v, want context.Canceled", limit, err)
		}
	}
}

// TestSortEntries checks a listing comes out in order whatever order it
// was in and however its kinds mix: directories first, then everything
// else, by name.
func TestSortEntries(t *testing.T) {
	want := []TreeEntry{
		{Name: "a", Kind: EntryDir}, {Name: "m", Kind: EntryDir},
		{Name: "b", Kind: EntrySymlink}, {Name: "c", Kind: EntryFile}, {Name: "d", Kind: EntrySubmodule},
		{Name: "e", Kind: EntryFile}, {Name: "f", Kind: EntrySymlink}, {Name: "g", Kind: EntryFile},
		{Name: "h", Kind: EntrySubmodule}, {Name: "i", Kind: EntryFile}, {Name: "j", Kind: EntrySymlink},
		{Name: "k", Kind: EntryFile}, {Name: "l", Kind: EntryFile}, {Name: "n", Kind: EntrySymlink},
	}
	rng := rand.New(rand.NewPCG(1, 2))
	for range 200 {
		got := slices.Clone(want)
		rng.Shuffle(len(got), func(i, j int) { got[i], got[j] = got[j], got[i] })
		sortEntries(got)
		if !slices.Equal(got, want) {
			t.Fatalf("sorted to %v", names(got))
		}
	}
}

func TestWriteBlob(t *testing.T) {
	r := openFileTree(t)
	hash := entryHash(t, r, "", "README.md")
	want, err := r.Blob(t.Context(), hash, 0)
	if err != nil {
		t.Fatal(err)
	}
	var got bytes.Buffer
	if err := r.WriteBlob(t.Context(), hash, &got); err != nil || !bytes.Equal(got.Bytes(), want) {
		t.Errorf("WriteBlob = %q, %v; want %q", got.Bytes(), err, want)
	}
	tree := entryHash(t, r, "", "cmd")
	if err := r.WriteBlob(t.Context(), tree, io.Discard); !errors.Is(err, ErrNotBlob) {
		t.Errorf("WriteBlob(a tree) err = %v, want ErrNotBlob", err)
	}
}

func TestLocate(t *testing.T) {
	r := openFileTree(t)
	for p, kind := range map[string]EntryKind{"": EntryDir, "/": EntryDir, "cmd": EntryDir, "/README.md": EntryFile, "cmd/../go.mod": EntryFile} {
		if e, err := Locate(t.Context(), r, "HEAD", p); err != nil || e.Kind != kind {
			t.Errorf("Locate(%q) = %+v, %v; want kind %v", p, e, err, kind)
		}
	}
	for _, p := range []string{"nope", "README.md/x", "nope/deeper"} {
		if _, err := Locate(t.Context(), r, "HEAD", p); !errors.Is(err, ErrPathNotFound) {
			t.Errorf("Locate(%q) err = %v, want ErrPathNotFound", p, err)
		}
	}
}
