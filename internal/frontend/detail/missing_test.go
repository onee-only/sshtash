// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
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
	m = drive.Press(m, "b")
	m = pickWhere(t, m, isBranch)
	if m = drive.Press(m, "enter"); m.ref.Full != ref.Full {
		t.Fatalf("picked %+v, want %+v again", m.ref, ref)
	}
	return m
}

// TestCodeMissingDirClimbs moves the branch past a commit that removes the
// directory the Code tab shows, and checks the tab climbs to the nearest
// directory left, with a note that lasts until the next key.
func TestCodeMissingDirClimbs(t *testing.T) {
	m, b := movingBranch(t)
	if m = enterPath(t, m, "a/b/c"); m.code.Dir() != "a/b/c" {
		t.Fatalf("codePath %q, want a/b/c", m.code.Dir())
	}

	if err := b.Remove("a/b/c/x.go").Commit("drop c").Err(); err != nil {
		t.Fatal(err)
	}
	m = reselectBranch(t, m)
	if m.code.Dir() != "a" {
		t.Fatalf("codePath %q, want a listing of a", m.code.Dir())
	}
	want := "/a  · b/c not found at " + git.ShortHash(m.rev)
	if !strings.Contains(plainView(m), want) {
		t.Errorf("view lacks %q:\n%s", want, plainView(m))
	}
	if !strings.Contains(plainView(m), "y.txt") {
		t.Errorf("a is not listed:\n%s", plainView(m))
	}

	if m = drive.Press(m, "j"); strings.Contains(plainView(m), "not found") {
		t.Errorf("the note outlived the next key:\n%s", plainView(m))
	}
}
