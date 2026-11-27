// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func newChangeKindsModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.ChangeKinds), metadata.Repo{Name: "changes", Path: "repo"})
}

// diffFromHistory opens the diff of the newest commit from the History tab.
func diffFromHistory(t *testing.T, m Model) Model {
	t.Helper()
	m = drive.Press(switchTo(m, tabHistory), "d")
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
	parent := m.commits[1]
	want := "parent " + git.ShortHash(parent.Hash) + " → master " + git.ShortHash(head.Hash)
	if bar := strings.TrimRight(lineWith(m, "→"), " "); bar != want {
		t.Errorf("diff bar = %q, want %q (no subject)", bar, want)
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
	if m = drive.Press(m, "esc"); m.diff.commit != "" || m.tab != tabHistory {
		t.Errorf("esc left the diff open (%q) or the tab %d", m.diff.commit, m.tab)
	}
}

// TestDiffFile checks a file's diff: hunk headers, the changed lines marked
// and numbered on their side, n/N through the files and esc back to the list.
func TestDiffFile(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	m = drive.Press(diffCursorOn(t, m, "poem.txt"), "enter")
	view := plainView(m)
	for _, want := range []string{"@@ -7,7 +7,7 @@", "10    │ -line 10", "   10 │ +line 10 edited", " 9  9 │  line 9", "@@ -22,7 +22,7 @@"} {
		if !strings.Contains(view, want) {
			t.Errorf("diff lacks %q:\n%s", want, view)
		}
	}
	if bar := lineWith(m, "poem.txt  M"); !strings.HasPrefix(bar, "poem.txt  M  +2 −2  5/6") {
		t.Errorf("diff bar = %q, want the file, its counts and its place", bar)
	}
	if bar := lineWith(m, "→"); !strings.Contains(bar, "→ master "+git.ShortHash(m.diff.commit)) {
		t.Errorf("diff bar = %q, want what is compared above the file", bar)
	}

	if m = drive.Press(m, "n"); !strings.Contains(plainView(m), "Subproject commit "+git_util.ChangeKindsSubmoduleAfter) {
		t.Errorf("n did not show the next file:\n%s", plainView(m))
	}
	if m = drive.Press(m, "n"); m.diff.changes[m.diff.cursor].Path() != "vendor/lib" {
		t.Error("n moved past the last file")
	}
	if m = drive.Press(m, "N", "N"); !strings.Contains(plainView(m), "Renamed without changes.") {
		t.Errorf("N N did not reach the rename:\n%s", plainView(m))
	}
	if m = drive.Press(m, "N"); !strings.Contains(plainView(m), "Binary file not shown.") {
		t.Errorf("binary file:\n%s", plainView(m))
	}
	if m = drive.Press(m, "esc"); m.diff.open || !strings.Contains(plainView(m), "M  poem.txt") {
		t.Errorf("esc did not return to the list:\n%s", plainView(m))
	}
	if footer := lineWith(m, "esc/q close"); footer == "" {
		t.Error("list hints not back")
	}
}

// TestDiffFromBlame checks d on a blamed line opens that commit's diff on the
// file.
func TestDiffFromBlame(t *testing.T) {
	m := drive.Press(openPath(t, newChangeKindsModel(t), "poem.txt"), "a")
	m = drive.Press(m, strings.Split(strings.Repeat("j", 9), "")...)
	m = drive.Press(m, "d")
	if m.diff.commit != m.rev || !m.diff.open || m.diff.changes[m.diff.cursor].Path() != "poem.txt" {
		t.Fatalf("diff %s open %v; want poem.txt in the newest commit's diff", git.ShortHash(m.diff.commit), m.diff.open)
	}
	if !strings.Contains(plainView(m), "+line 10 edited") {
		t.Errorf("diff not shown:\n%s", plainView(m))
	}
	// Back through the diff to the blamed file, as it was.
	if m = drive.Press(m, "esc", "esc"); m.diff.commit != "" || !m.blameShown() || m.file.line != 9 {
		t.Errorf("after esc esc: diff %q, blame %v, cursor %d", m.diff.commit, m.blameShown(), m.file.line)
	}
}

// TestDiffFocusUnchanged checks d on a file the commit did not change lists
// the commit's files with a note.
func TestDiffFocusUnchanged(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = drive.Press(openPath(t, m, "README.md"), "d")
	if m.diff.open || !m.diff.listed {
		t.Fatalf("open %v listed %v, want the list", m.diff.open, m.diff.listed)
	}
	if bar := lineWith(m, "README.md is not changed here."); !strings.Contains(bar, "→ master "+git.ShortHash(m.rev)) {
		t.Errorf("diff bar = %q, want the commit and a note", bar)
	}
}

// TestDiffStaleAndCancelled checks replies for a diff no longer open are
// dropped, and leaving the screen cancels the diff's job.
func TestDiffStaleAndCancelled(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	m = drive.Press(m, "esc")

	closed, cmd := m.Update(drive.Key("d"))
	late := drive.Replies(cmd)
	if len(late) == 0 {
		t.Fatal("d started nothing")
	}
	closed = drive.Press(closed, "esc")
	for _, msg := range late {
		closed = drive.Send(closed, msg)
	}
	if closed.diff.commit != "" || closed.diff.listed {
		t.Errorf("a late reply reopened the diff:\n%s", plainView(closed))
	}

	m, cmd = m.openDiff(m.rev, "")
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

func newBranchedModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.Branched), metadata.Repo{Name: "branched", Path: "repo"})
}

// pickOther picks, in the open picker, the branch that is not ref.
func pickOther(t *testing.T, m Model, ref string) Model {
	t.Helper()
	for i, r := range m.picker.refs {
		if r.Kind == git.RefBranch && r.Name != ref {
			m.picker.cursor = i
			return drive.Press(m, "enter")
		}
	}
	t.Fatalf("no branch but %s", ref)
	return m
}

// rowsOf is the diff list's changes as status letters and paths.
func rowsOf(m Model) string {
	var out []string
	for _, c := range m.diff.changes {
		out = append(out, c.Status.Letter()+" "+c.Path())
	}
	return strings.Join(out, ", ")
}

// TestDiffCompare checks b compares the diff's commit against another branch
// from their merge base, . compares the trees directly, and esc goes back to
// the commit's own diff, then closes it.
func TestDiffCompare(t *testing.T) {
	m := drive.Press(newBranchedModel(t), "d") // HEAD is the feature branch
	if !strings.Contains(lineWith(m, "esc/q close"), "b compare") {
		t.Errorf("hints = %q, want b compare", lineWith(m, "esc/q close"))
	}
	m = drive.Press(m, "b")
	if !m.pickerOpen || !strings.Contains(plainView(m), "Compare "+git.ShortHash(m.diff.commit)+" against") {
		t.Fatalf("b did not open the picker to compare:\n%s", plainView(m))
	}
	if r, _ := m.picker.selected(); r.Full != m.headRef.Full {
		t.Errorf("picker starts on %s, want HEAD's ref", r.Name)
	}
	m = pickOther(t, m, "feature/widget")
	main := m.diff.base.Name
	if m.pickerOpen || m.diff.base.Full == "" || rowsOf(m) != "A widget.txt" {
		t.Fatalf("compare: picker %v, base %q, rows %q; want only the feature's file", m.pickerOpen, main, rowsOf(m))
	}
	want := "merge base " + git.ShortHash(m.diff.cmp.Base) + " of " + main + " → feature/widget " + git.ShortHash(m.diff.commit) + "  1 file"
	if bar := lineWith(m, "→"); !strings.HasPrefix(bar, want) {
		t.Errorf("bar = %q, want %q", bar, want)
	}
	if footer := lineWith(m, "esc/q commit"); !strings.Contains(footer, ". direct") || !strings.Contains(footer, "b base") {
		t.Errorf("hints = %q", footer)
	}

	m = drive.Press(m, ".")
	if !m.diff.twoDot || rowsOf(m) != "M app.txt, A widget.txt" || !strings.HasPrefix(lineWith(m, "→"), main+" "+git.ShortHash(m.diff.cmp.Base)+" → feature/widget") {
		t.Errorf("direct: rows %q:\n%s", rowsOf(m), plainView(m))
	}
	if footer := lineWith(m, "esc/q commit"); !strings.Contains(footer, ". from merge base") {
		t.Errorf("hints = %q", footer)
	}

	// The open file stays open across a change of base.
	m = drive.Press(diffCursorOn(t, m, "widget.txt"), "enter", ".")
	if !m.diff.open || m.diff.changes[m.diff.cursor].Path() != "widget.txt" || m.diff.twoDot {
		t.Errorf("after . on a file: open %v on %q, two dots %v", m.diff.open, m.diff.changes[m.diff.cursor].Path(), m.diff.twoDot)
	}

	if m = drive.Press(m, "esc", "esc"); m.diff.base.Full != "" || m.diff.commit == "" || rowsOf(m) != "A widget.txt" {
		t.Errorf("esc esc: base %q, rows %q; want the commit's own diff", m.diff.base.Name, rowsOf(m))
	}
	if m = drive.Press(m, "esc"); m.diff.commit != "" {
		t.Error("third esc left the diff open")
	}
}

// TestDiffCompareHash checks a commit typed in the compare picker becomes
// the base, and a base the commit descends from offers no toggle.
func TestDiffCompareHash(t *testing.T) {
	m := drive.Press(newBranchedModel(t), "d")
	base := hashOf(t, m, "base commit")
	m = typeHash(m, base)
	if m.pickerOpen || m.diff.base.Name != base || rowsOf(m) != "A widget.txt" {
		t.Fatalf("hash base: picker %v, base %q, rows %q", m.pickerOpen, m.diff.base.Name, rowsOf(m))
	}
	if bar := lineWith(m, "→"); !strings.HasPrefix(bar, base+" → feature/widget") || !strings.HasSuffix(strings.TrimRight(bar, " "), "  1 file") {
		t.Errorf("bar = %q, want the ancestor itself compared from", bar)
	}
	if footer := lineWith(m, "esc/q commit"); strings.Contains(footer, ". ") {
		t.Errorf("hints offer a toggle for an ancestor: %q", footer)
	}
	if m = drive.Press(m, "."); m.diff.twoDot {
		t.Error(". toggled a comparison where both ways are the same")
	}
	if m = drive.Press(m, "b", "esc"); m.pickerOpen || m.diff.base.Name != base {
		t.Errorf("esc in the picker: open %v, base %q; want the comparison kept", m.pickerOpen, m.diff.base.Name)
	}
}

// TestDiffBarRoot checks a root commit's diff is shown as from an empty tree.
func TestDiffBarRoot(t *testing.T) {
	m := drive.Press(switchTo(newChangeKindsModel(t), tabHistory), "j", "d")
	if bar := strings.TrimRight(lineWith(m, "→"), " "); bar != "empty tree → "+git.ShortHash(m.diff.commit) {
		t.Errorf("diff bar = %q, want from an empty tree", bar)
	}
}
