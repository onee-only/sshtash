// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// movingBranch opens a screen on a repository whose branch has a/b/c/x.go,
// and returns a Builder that can move the branch on afterwards.
func movingBranch(t *testing.T) (Model, *git_util.Builder) {
	t.Helper()
	var b *git_util.Builder
	m := newModel(t, func(fs billy.Filesystem) error {
		b = git_util.NewBareRepo(fs, "repo").
			Write("a/b/c/x.go", "package c\n").
			Write("a/y.txt", "y\n").
			Write("z.txt", "z\n").
			Commit("first")
		return b.Err()
	}, metadata.Repo{Name: "moving", Path: "repo"})
	return m, b
}

// reselectBranch picks the branch again in the picker, which re-resolves it
// and keeps the Code directory.
func reselectBranch(t *testing.T, m Model) Model {
	t.Helper()
	ref := m.ref
	m = press(m, "b")
	m.picker.cursor = 0
	if m = press(m, "enter"); m.ref.Full != ref.Full {
		t.Fatalf("picked %+v, want %+v again", m.ref, ref)
	}
	return m
}

// TestCodeMissingDirClimbs moves the branch past a commit that removes the
// directory the Code tab shows, and checks the tab climbs to the nearest
// directory left, with a note that lasts until the next key.
func TestCodeMissingDirClimbs(t *testing.T) {
	m, b := movingBranch(t)
	m = switchTo(m, tabCode)
	for _, dir := range []string{"a", "a/b", "a/b/c"} {
		for i, e := range m.codeEntries {
			if e.Path == dir {
				m.codeCursor = i
			}
		}
		m = press(m, "enter")
	}
	if m.codePath != "a/b/c" {
		t.Fatalf("codePath %q, want a/b/c", m.codePath)
	}

	if err := b.Remove("a/b/c/x.go").Commit("drop c").Err(); err != nil {
		t.Fatal(err)
	}
	m = reselectBranch(t, m)
	if m.codePath != "a" || m.codeErr != nil {
		t.Fatalf("codePath %q err %v; want a listing of a", m.codePath, m.codeErr)
	}
	want := "/a  · b/c not found at " + shortHash(m.rev)
	if !strings.Contains(plainView(m), want) {
		t.Errorf("view lacks %q:\n%s", want, plainView(m))
	}
	if !strings.Contains(plainView(m), "y.txt") {
		t.Errorf("a is not listed:\n%s", plainView(m))
	}

	if m = press(m, "j"); strings.Contains(plainView(m), "not found") {
		t.Errorf("the note outlived the next key:\n%s", plainView(m))
	}
}

// TestCodeMissingDirCursor checks the cursor lands on the part of the missing
// path that is left, here a file where the directory was.
func TestCodeMissingDirCursor(t *testing.T) {
	m, b := movingBranch(t)
	m = switchTo(m, tabCode)
	for i, e := range m.codeEntries {
		if e.Path == "a" {
			m.codeCursor = i
		}
	}
	m = press(m, "enter")
	for i, e := range m.codeEntries {
		if e.Path == "a/b" {
			m.codeCursor = i
		}
	}
	m = press(m, "enter")

	// a/b becomes a file, sorted after a/a.txt so the cursor has to move.
	b.Remove("a/b/c/x.go")
	wtfs := b.Worktree().Filesystem() // Remove leaves the emptied directories
	for _, dir := range []string{"a/b/c", "a/b"} {
		if err := wtfs.Remove(dir); err != nil {
			t.Fatal(err)
		}
	}
	if err := b.Write("a/a.txt", "0\n").Write("a/b", "now a file\n").Commit("b is a file").Err(); err != nil {
		t.Fatal(err)
	}
	m = reselectBranch(t, m)
	if m.codePath != "a" {
		t.Fatalf("codePath %q, want a", m.codePath)
	}
	if e, _ := m.currentEntry(); e.Path != "a/b" || m.codeCursor == 0 {
		t.Errorf("cursor %d on %q, want the file a/b", m.codeCursor, e.Path)
	}
}

// failingTree fails every listing of one directory with an error other than
// a missing path.
type failingTree struct {
	Git
	dir string
}

func (f failingTree) Tree(rev, dir string) ([]git.TreeEntry, error) {
	if dir == f.dir {
		return nil, errors.New("disk on fire")
	}
	return f.Git.Tree(rev, dir)
}

// TestCodeTreeErrorShown checks a real failure is shown in place of the
// listing instead of climbing.
func TestCodeTreeErrorShown(t *testing.T) {
	m, _ := movingBranch(t)
	m.git = failingTree{Git: m.git, dir: "a"}
	m = switchTo(m, tabCode)
	for i, e := range m.codeEntries {
		if e.Path == "a" {
			m.codeCursor = i
		}
	}
	m = press(m, "enter")
	plain := plainView(m)
	if m.codePath != "a" || !strings.Contains(plain, "Failed to load tree") || !strings.Contains(plain, "disk on fire") {
		t.Errorf("codePath %q; want the error shown for a:\n%s", m.codePath, plain)
	}
}
