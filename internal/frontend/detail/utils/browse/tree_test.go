// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package browse

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/limits"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// open builds a fixture and opens it, returning its HEAD commit hash too.
func open(t *testing.T, build func(billy.Filesystem, string) *git_util.Builder) (*git.Repository, string) {
	t.Helper()
	fs := memfs.New()
	b := build(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r, b.Head().String()
}

// files builds a repository of one commit holding files, path to content.
func files(files map[string]string) func(billy.Filesystem, string) *git_util.Builder {
	return func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := git_util.NewBareRepo(fs, rel)
		for p, content := range files {
			b = b.Write(p, content)
		}
		return b.Commit("files")
	}
}

func TestReadReadme(t *testing.T) {
	for _, tc := range []struct {
		name  string
		files map[string]string
		want  string // the README's name, "" for none
	}{
		{"markdown", map[string]string{"README.md": "# md", "main.go": "package main"}, "README.md"},
		{"markdown over plain", map[string]string{"README": "plain", "readme.markdown": "# md"}, "readme.markdown"},
		{"plain", map[string]string{"README.txt": "plain"}, "README.txt"},
		{"none", map[string]string{"main.go": "package main", "docs/README.md": "# not at the root"}, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			r, head := open(t, files(tc.files))
			got, err := ReadReadme(t.Context(), r, head)
			if err != nil {
				t.Fatalf("ReadReadme: %v", err)
			}
			if got.Name != tc.want || got.Raw != tc.files[tc.want] {
				t.Errorf("ReadReadme = %q (%q), want %q", got.Name, got.Raw, tc.want)
			}
		})
	}
}

func TestReadReadmeTooLarge(t *testing.T) {
	r, head := open(t, files(map[string]string{"README.md": strings.Repeat("a", int(MaxBlobSize())+1)}))
	got, err := ReadReadme(t.Context(), r, head)
	if !errors.Is(err, git.ErrTooLarge) || got.Name != "README.md" || got.Raw != "" {
		t.Errorf("ReadReadme = %q, %d bytes, %v; want README.md unread, git.ErrTooLarge", got.Name, len(got.Raw), err)
	}
}

// TestFileSizeSet checks the file size is the one set (limits.file_size).
func TestFileSizeSet(t *testing.T) {
	old := limits.Get()
	t.Cleanup(func() { limits.Set(old) })
	l := old
	l.FileSize = 10
	limits.Set(l)
	if TooLarge() != "over 10 bytes" {
		t.Errorf("TooLarge = %q", TooLarge())
	}
	r, head := open(t, files(map[string]string{"README.md": "eleven byte"}))
	if _, err := ReadReadme(t.Context(), r, head); !errors.Is(err, git.ErrTooLarge) {
		t.Errorf("ReadReadme of 11 bytes over 10: %v, want git.ErrTooLarge", err)
	}
}

func TestNearestDir(t *testing.T) {
	r, head := open(t, files(map[string]string{"a/b/x.txt": "x", "a/y.txt": "y"}))
	for dir, want := range map[string]string{
		"a/b":     "a/b",
		"a/b/c/d": "a/b",
		"a/y.txt": "a", // a file is not a directory
		"gone":    "",
	} {
		got, entries, err := NearestDir(t.Context(), r, head, dir)
		if err != nil || got != want || len(entries) == 0 {
			t.Errorf("NearestDir(%q) = %q, %d entries, %v; want %q", dir, got, len(entries), err, want)
		}
	}
}

func TestReadFile(t *testing.T) {
	r, head := open(t, git_util.FileKinds)
	for p, want := range map[string]File{
		"src/main.go": {Kind: Text, Size: 63},
		"empty.txt":   {Kind: Empty},
		"image.bin":   {Kind: Binary, Size: 8},
		"link":        {Kind: Symlink, Size: len("src/main.go"), Target: "src/main.go"},
		"vendor/lib":  {Kind: Submodule, Target: git_util.FileKindsSubmoduleCommit},
	} {
		got, err := ReadFile(t.Context(), r, head, p, nil)
		if err != nil {
			t.Errorf("ReadFile(%s): %v", p, err)
			continue
		}
		if got.Kind != want.Kind || got.Size != want.Size || got.Target != want.Target {
			t.Errorf("ReadFile(%s) = kind %d, %d bytes, target %q; want kind %d, %d bytes, target %q",
				p, got.Kind, got.Size, got.Target, want.Kind, want.Size, want.Target)
		}
		if (got.Kind == Text) != (len(got.Data) > 0) {
			t.Errorf("ReadFile(%s): %d bytes of data for kind %d", p, len(got.Data), got.Kind)
		}
	}

	if _, err := ReadFile(t.Context(), r, head, "big.log", nil); !errors.Is(err, git.ErrTooLarge) {
		t.Errorf("ReadFile(big.log) = %v, want git.ErrTooLarge", err)
	}
}

// TestReadFileFromEntry reads through an entry already listed, without
// listing its directory again.
func TestReadFileFromEntry(t *testing.T) {
	r, head := open(t, git_util.FileKinds)
	entries, err := r.Tree(t.Context(), head, "src")
	if err != nil {
		t.Fatal(err)
	}
	trees := &countingTrees{Reader: r}
	got, err := ReadFile(t.Context(), trees, head, entries[0].Path, &entries[0])
	if err != nil || got.Kind != Text || trees.n != 0 {
		t.Errorf("ReadFile = kind %d, %v, after %d listings; want text, no listing", got.Kind, err, trees.n)
	}
}

type countingTrees struct {
	Reader
	n int
}

func (c *countingTrees) Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error) {
	c.n++
	return c.Reader.Tree(ctx, rev, dir)
}

func TestReadFileMissing(t *testing.T) {
	r, head := open(t, files(map[string]string{"a/b/x.txt": "x", "a/y.txt": "y"}))
	for p, dir := range map[string]string{
		"a/b/gone.txt":   "a/b",
		"a/b":            "a", // a directory is not a file
		"a/b/c/d/x.txt":  "a/b",
		"nowhere/at/all": "",
	} {
		_, err := ReadFile(t.Context(), r, head, p, nil)
		var missing *MissingError
		if !errors.As(err, &missing) || missing.Path != p || missing.Dir != dir {
			t.Errorf("ReadFile(%s) = %v; want it missing, nearest directory %q", p, err, dir)
		}
	}
}
