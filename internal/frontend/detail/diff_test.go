// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func newChangeKindsModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.ChangeKinds), metadata.Repo{Name: "changes", Path: "repo"})
}

// diffFromHistory opens the diff of the newest commit from the History tab.
func diffFromHistory(t *testing.T, m Model) Model {
	t.Helper()
	m = press(switchTo(m, tabHistory), "d")
	if !m.diff.listed || m.diff.err != nil {
		t.Fatalf("diff not listed (err %v):\n%s", m.diff.err, plainView(m))
	}
	return m
}

// diffCursorOn puts the diff list's cursor on the change to p.
func diffCursorOn(t *testing.T, m Model, p string) Model {
	t.Helper()
	for i, c := range m.diff.changes {
		if c.Path() == p {
			m.diff.cursor = i
			return m
		}
	}
	t.Fatalf("no change to %s", p)
	return m
}

// TestDiffList checks d in History lists the files the commit changed, git
// status style, with each file's line counts once it is diffed.
func TestDiffList(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	head := m.commits[0]
	if bar := lineWith(m, git.ShortHash(head.Hash)); !strings.Contains(bar, head.Subject) {
		t.Errorf("diff bar = %q, want the commit's subject", bar)
	}
	for _, want := range []struct{ row, stat string }{
		{"A  added.txt", "+1"},
		{"D  gone.txt", "−1"},
		{"M  image.bin", "binary"},
		{"R  old/name.txt → new/name.txt", "+0"},
		{"M  poem.txt", "+2 −2"},
		{"M  vendor/lib", "+1 −1"},
	} {
		if l := lineWith(m, want.row); !strings.HasSuffix(strings.TrimRight(l, " "), want.stat) {
			t.Errorf("row %q = %q, want it to end in %q", want.row, l, want.stat)
		}
	}
	if footer := lineWith(m, "esc/q close"); !strings.Contains(footer, "enter diff") {
		t.Errorf("hints = %q", footer)
	}
	if m = press(m, "esc"); m.diff.commit != "" || m.tab != tabHistory {
		t.Errorf("esc left the diff open (%q) or the tab %d", m.diff.commit, m.tab)
	}
}

// TestDiffFile checks a file's diff: hunk headers, the changed lines marked
// and numbered on their side, n/N through the files and esc back to the list.
func TestDiffFile(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	m = press(diffCursorOn(t, m, "poem.txt"), "enter")
	view := plainView(m)
	for _, want := range []string{"@@ -7,7 +7,7 @@", "10    │ -line 10", "   10 │ +line 10 edited", " 9  9 │  line 9", "@@ -22,7 +22,7 @@"} {
		if !strings.Contains(view, want) {
			t.Errorf("diff lacks %q:\n%s", want, view)
		}
	}
	if bar := lineWith(m, "poem.txt  M"); !strings.HasPrefix(bar, git.ShortHash(m.diff.commit)) || !strings.Contains(bar, "+2 −2  5/6") {
		t.Errorf("diff bar = %q, want the commit, the file, its counts and its place", bar)
	}

	if m = press(m, "n"); !strings.Contains(plainView(m), "Subproject commit "+git_util.ChangeKindsSubmoduleAfter) {
		t.Errorf("n did not show the next file:\n%s", plainView(m))
	}
	if m = press(m, "n"); m.diff.changes[m.diff.cursor].Path() != "vendor/lib" {
		t.Error("n moved past the last file")
	}
	if m = press(m, "N", "N"); !strings.Contains(plainView(m), "Renamed without changes.") {
		t.Errorf("N N did not reach the rename:\n%s", plainView(m))
	}
	if m = press(m, "N"); !strings.Contains(plainView(m), "Binary file not shown.") {
		t.Errorf("binary file:\n%s", plainView(m))
	}
	if m = press(m, "esc"); m.diff.open || !strings.Contains(plainView(m), "M  poem.txt") {
		t.Errorf("esc did not return to the list:\n%s", plainView(m))
	}
	if footer := lineWith(m, "esc/q close"); footer == "" {
		t.Error("list hints not back")
	}
}

// TestDiffFromBlame checks d on a blamed line opens that commit's diff on the
// file.
func TestDiffFromBlame(t *testing.T) {
	m := press(openPath(t, newChangeKindsModel(t), "poem.txt"), "a")
	m = press(m, strings.Split(strings.Repeat("j", 9), "")...)
	m = press(m, "d")
	if m.diff.commit != m.rev || !m.diff.open || m.diff.changes[m.diff.cursor].Path() != "poem.txt" {
		t.Fatalf("diff %s open %v; want poem.txt in the newest commit's diff", git.ShortHash(m.diff.commit), m.diff.open)
	}
	if !strings.Contains(plainView(m), "+line 10 edited") {
		t.Errorf("diff not shown:\n%s", plainView(m))
	}
	// Back through the diff to the blamed file, as it was.
	if m = press(m, "esc", "esc"); m.diff.commit != "" || !m.blameShown() || m.file.line != 9 {
		t.Errorf("after esc esc: diff %q, blame %v, cursor %d", m.diff.commit, m.blameShown(), m.file.line)
	}
}

// TestDiffFocusUnchanged checks d on a file the commit did not change lists
// the commit's files with a note.
func TestDiffFocusUnchanged(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = press(openPath(t, m, "README.md"), "d")
	if m.diff.open || !m.diff.listed {
		t.Fatalf("open %v listed %v, want the list", m.diff.open, m.diff.listed)
	}
	if bar := lineWith(m, "README.md is not changed in "+git.ShortHash(m.rev)); !strings.HasPrefix(bar, git.ShortHash(m.rev)) {
		t.Errorf("diff bar = %q, want the commit and a note", bar)
	}
}

// TestDiffOpenFile checks o opens the file at the diff's commit, and going
// back returns to the diff as it was.
func TestDiffOpenFile(t *testing.T) {
	m := newChangeKindsModel(t)
	first := hashOf(t, m, "write the files")
	m = press(switchTo(m, tabHistory), "j", "d")
	if git.ShortHash(m.diff.commit) != first {
		t.Fatalf("diff of %s, want the first commit", git.ShortHash(m.diff.commit))
	}
	m = press(diffCursorOn(t, m, "poem.txt"), "enter", "o")
	if m.diff.commit != "" || git.ShortHash(m.rev) != first || m.file.path != "poem.txt" || !strings.Contains(plainView(m), "line 10") {
		t.Fatalf("o: diff %q, at %s with %q open:\n%s", m.diff.commit, git.ShortHash(m.rev), m.file.path, plainView(m))
	}
	m = press(m, "esc", "esc") // the file, then back
	if git.ShortHash(m.diff.commit) != first || !m.diff.open || m.diff.changes[m.diff.cursor].Path() != "poem.txt" {
		t.Errorf("back: diff %q open %v; want the diff on poem.txt", git.ShortHash(m.diff.commit), m.diff.open)
	}
}

// TestDiffDeletedFileNotOpened checks o on a deleted file only explains.
func TestDiffDeletedFileNotOpened(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	m = press(diffCursorOn(t, m, "gone.txt"), "o")
	if m.diff.commit == "" || m.file.path != "" || !strings.HasPrefix(lineWith(m, "gone.txt is deleted in"), git.ShortHash(m.diff.commit)) {
		t.Errorf("o on a deleted file: diff %q, file %q:\n%s", m.diff.commit, m.file.path, plainView(m))
	}
}

// TestDiffStaleAndCancelled checks a reply for a diff no longer open is
// dropped, and leaving the screen cancels the diff's job.
func TestDiffStaleAndCancelled(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	m = press(m, "esc")
	if m, _ = m.Update(fileDiffedMsg{id: 0, index: 0}); m.diff.commit != "" {
		t.Error("a stale reply reopened the diff")
	}

	m, cmd := m.openDiff(m.rev, "")
	if cmd == nil || m.diffStop == nil {
		t.Fatal("no list job started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.diffStop = cancel
	m.leave()
	if ctx.Err() == nil {
		t.Error("leaving the screen left the diff's job running")
	}
}
