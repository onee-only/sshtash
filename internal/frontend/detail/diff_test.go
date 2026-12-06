// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"regexp"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// The diff view's own behaviour is tested in its package; these tests are of
// how the screen opens it, from where, and what it gives it.

func newChangeKindsModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.ChangeKinds), metadata.Repo{Name: "changes", Path: "repo"})
}

// diffFromHistory opens the diff of the newest commit from the History tab.
func diffFromHistory(t *testing.T, m Model) Model {
	t.Helper()
	m = drive.Press(switchTo(m, tabHistory), "d")
	if !m.diff.IsOpen() || rowsOf(m) == "" {
		t.Fatalf("diff not listed:\n%s", plainView(m))
	}
	return m
}

// changeRow matches a row of the diff's list: the cursor, the status and the
// path.
var changeRow = regexp.MustCompile(`^(> |  )([AMDR])  (\S.*?)(\s{2,}|$)`)

// rowsOf is the diff list shown, as status letters and paths.
func rowsOf(m Model) string {
	var out []string
	for _, l := range strings.Split(plainView(m), "\n") {
		if r := changeRow.FindStringSubmatch(l); r != nil {
			out = append(out, r[2]+" "+r[3])
		}
	}
	return strings.Join(out, ", ")
}

// TestDiffFromHistory checks d in History opens the commit's diff over the
// tab, named by the ref it is the tip of, and esc returns to the tab.
func TestDiffFromHistory(t *testing.T) {
	m := diffFromHistory(t, newChangeKindsModel(t))
	commits := commitsOf(t, m)
	want := "parent " + git.ShortHash(commits[1].Hash) + " → master " + git.ShortHash(commits[0].Hash)
	if bar := strings.TrimRight(lineWith(m, "→"), " "); bar != want {
		t.Errorf("diff bar = %q, want %q", bar, want)
	}
	if footer := lineWith(m, "esc/q close"); !strings.Contains(footer, "enter diff") {
		t.Errorf("hints = %q, want the diff's", footer)
	}
	if m = drive.Press(m, "esc"); m.diff.IsOpen() || m.tab != tabHistory {
		t.Errorf("esc left the diff open (%v) or the tab %d", m.diff.IsOpen(), m.tab)
	}

	// An older commit is not the ref's tip: it goes by its hash alone.
	m = drive.Press(m, "j", "d")
	if bar := strings.TrimRight(lineWith(m, "→"), " "); bar != "empty tree → "+git.ShortHash(commits[1].Hash) {
		t.Errorf("diff bar = %q, want the root commit by its hash", bar)
	}
}

// TestDiffFromBlame checks d on a blamed line opens that commit's diff on the
// file, and esc returns to the blamed file as it was.
func TestDiffFromBlame(t *testing.T) {
	m := drive.Press(openPath(t, newChangeKindsModel(t), "poem.txt"), "a")
	m = drive.Press(m, strings.Split(strings.Repeat("j", 9), "")...)
	m = drive.Press(m, "d")
	if m.diff.Commit() != m.rev || lineWith(m, "poem.txt  M") == "" || !strings.Contains(plainView(m), "+line 10 edited") {
		t.Fatalf("diff %s; want poem.txt open in the newest commit's diff:\n%s", git.ShortHash(m.diff.Commit()), plainView(m))
	}
	if m = drive.Press(m, "esc", "esc"); m.diff.IsOpen() || !strings.HasPrefix(lineWith(m, "│ line 10"), git.ShortHash(m.rev)) || m.file.Place().Line != 9 {
		t.Errorf("after esc esc: diff open %v, file %+v:\n%s", m.diff.IsOpen(), m.file.Place(), plainView(m))
	}
}

// TestDiffFocusUnchanged checks d on a file the commit did not change lists
// the commit's files, with a note until the next key.
func TestDiffFocusUnchanged(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = drive.Press(openPath(t, m, "README.md"), "d")
	if rowsOf(m) == "" {
		t.Fatalf("want the list:\n%s", plainView(m))
	}
	if bar := lineWith(m, "README.md is not changed here."); !strings.Contains(bar, "→ master "+git.ShortHash(m.rev)) {
		t.Errorf("diff bar = %q, want the commit and a note", bar)
	}
	if m = drive.Press(m, "j"); lineWith(m, "is not changed here") != "" {
		t.Error("the note outlived the next key")
	}
}

// TestDiffStaleReplies checks replies for a diff closed before they arrived
// do not reopen it.
func TestDiffStaleReplies(t *testing.T) {
	m := drive.Press(diffFromHistory(t, newChangeKindsModel(t)), "esc")
	m, cmd := m.Update(drive.Key("d"))
	asked := drive.Replies(cmd) // History asks the screen for the diff
	if len(asked) != 1 {
		t.Fatalf("d yielded %v", asked)
	}
	m, cmd = m.Update(asked[0])
	late := drive.Replies(cmd)
	if len(late) == 0 {
		t.Fatal("d started nothing")
	}
	m = drive.Press(m, "esc")
	for _, msg := range late {
		m = drive.Send(m, msg)
	}
	if m.diff.IsOpen() || rowsOf(m) != "" {
		t.Errorf("a late reply reopened the diff:\n%s", plainView(m))
	}
}

func newBranchedModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.Branched), metadata.Repo{Name: "branched", Path: "repo"})
}

// pickOther picks, in the open picker, the branch that is not ref.
func pickOther(t *testing.T, m Model, ref string) Model {
	t.Helper()
	return drive.Press(pickWhere(t, m, func(r git.Ref) bool { return r.Kind == git.RefBranch && r.Name != ref }), "enter")
}

// TestDiffCompare checks b opens the picker to compare the diff's commit,
// seeded on HEAD's ref, and the ref picked is compared against; esc goes
// back to the commit's own diff, then closes it.
func TestDiffCompare(t *testing.T) {
	m := drive.Press(newBranchedModel(t), "d") // HEAD is the feature branch
	m = drive.Press(m, "b")
	if !m.picker.IsOpen() || !strings.Contains(plainView(m), "Compare "+git.ShortHash(m.diff.Commit())+" against") {
		t.Fatalf("b did not open the picker to compare:\n%s", plainView(m))
	}
	if r, _ := m.picker.Selected(); r.Full != m.head.ref.Full {
		t.Errorf("picker starts on %s, want HEAD's ref", r.Name)
	}
	m = pickOther(t, m, "feature/widget")
	main := m.diff.Base()
	if m.picker.IsOpen() || main.Full == "" || rowsOf(m) != "A widget.txt" {
		t.Fatalf("compare: picker %v, base %q, rows %q; want only the feature's file", m.picker.IsOpen(), main.Name, rowsOf(m))
	}
	want := "merge base " + git.ShortHash(hashOf(t, m, "base commit")) + " of " + main.Name + " → feature/widget " + git.ShortHash(m.diff.Commit()) + "  1 file"
	if bar := lineWith(m, "→"); !strings.HasPrefix(bar, want) {
		t.Errorf("bar = %q, want %q", bar, want)
	}

	// Reopened, the picker starts on the base.
	if m = drive.Press(m, "b"); func() bool { r, _ := m.picker.Selected(); return r.Full != main.Full }() {
		t.Error("the picker does not start on the current base")
	}
	if m = drive.Press(m, "esc"); m.picker.IsOpen() || m.diff.Base() != main {
		t.Errorf("esc in the picker: open %v, base %q; want the comparison kept", m.picker.IsOpen(), m.diff.Base().Name)
	}

	if m = drive.Press(m, "esc"); m.diff.Base().Full != "" || !m.diff.IsOpen() {
		t.Errorf("esc: base %q; want the commit's own diff", m.diff.Base().Name)
	}
	if m = drive.Press(m, "esc"); m.diff.IsOpen() {
		t.Error("second esc left the diff open")
	}
}

// TestDiffCompareHash checks a commit typed in the compare picker becomes
// the base.
func TestDiffCompareHash(t *testing.T) {
	m := drive.Press(newBranchedModel(t), "d")
	base := hashOf(t, m, "base commit")
	m = typeHash(m, base)
	if m.picker.IsOpen() || m.diff.Base().Name != base || rowsOf(m) != "A widget.txt" {
		t.Fatalf("hash base: picker %v, base %q, rows %q", m.picker.IsOpen(), m.diff.Base().Name, rowsOf(m))
	}
}
