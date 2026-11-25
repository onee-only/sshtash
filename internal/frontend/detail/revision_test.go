// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// leaves reports whether pressing key asks the parent to go back to the list.
func leaves(m Model, key string) bool {
	_, cmd := m.Update(keyPress(key))
	if cmd == nil {
		return false
	}
	_, ok := cmd().(BackMsg)
	return ok
}

// historyCursorOn moves the History cursor onto the commit with subject.
func historyCursorOn(t *testing.T, m Model, subject string) Model {
	t.Helper()
	for i, c := range m.commits {
		if c.Subject == subject {
			m.histCursor = i
			return m
		}
	}
	t.Fatalf("no commit %q on the History page", subject)
	return m
}

func newLinearModel(t *testing.T, configure ...func(*Model)) Model {
	t.Helper()
	return newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"}, configure...)
}

// TestHistoryOpensCommit opens commits from the History tab with enter and
// space and checks that the screen moves to that commit's Code tab.
func TestHistoryOpensCommit(t *testing.T) {
	for _, key := range []string{"enter", "space"} {
		m := switchTo(newLinearModel(t), tabHistory)
		m = historyCursorOn(t, m, "initial commit")
		want := m.commits[m.histCursor].Hash

		m = press(m, key)
		if m.ref.Kind != git.RefCommit || m.rev != want {
			t.Fatalf("%s: ref %+v pinned to %s, want the commit %s", key, m.ref, m.rev, want)
		}
		if m.tab != tabCode {
			t.Errorf("%s: tab = %d, want Code", key, m.tab)
		}
		// The initial commit has only the README.
		if len(m.codeEntries) != 1 || m.codeEntries[0].Name != "README.md" {
			t.Errorf("%s: Code lists %v, want the initial commit's tree", key, m.codeEntries)
		}
		row := lineWith(m, "(commit)")
		if !strings.HasPrefix(row, shortHash(want)+" (commit)  initial commit") {
			t.Errorf("%s: control row = %q", key, row)
		}
		if strings.Count(row, shortHash(want)) != 1 {
			t.Errorf("%s: control row repeats the hash: %q", key, row)
		}
	}
}

// TestHistoryOpenShownCommit presses enter on the commit already shown, which
// does nothing.
func TestHistoryOpenShownCommit(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	ref := m.ref
	m = press(m, "enter")
	if m.ref != ref || m.tab != tabHistory || len(m.back) != 0 {
		t.Errorf("enter on the tip commit moved: ref %+v, tab %d, back %d", m.ref, m.tab, len(m.back))
	}
}

// TestBackRestoresRevision opens a commit from a later History page and
// checks that esc returns to the branch on that page, cursor and all.
func TestBackRestoresRevision(t *testing.T) {
	m := switchTo(newLinearModel(t, func(m *Model) { m.pageSize = 2 }), tabHistory)
	branch, pinned := m.ref, m.rev

	m = press(m, "l")
	m = historyCursorOn(t, m, "initial commit")
	m = press(m, "enter")
	// Browse the opened commit's history too, so going back has to reload
	// the branch's page rather than find it still in place.
	m = switchTo(m, tabHistory)
	if !strings.Contains(plainView(m), "esc prev rev") {
		t.Errorf("footer does not offer going back; got:\n%s", plainView(m))
	}

	m = press(m, "esc")
	if m.ref != branch || m.rev != pinned {
		t.Fatalf("esc returned to %+v at %s, want %+v at %s", m.ref, m.rev, branch, pinned)
	}
	if m.tab != tabHistory || m.histPage != 1 || m.commits[m.histCursor].Subject != "initial commit" {
		t.Errorf("History not restored: tab %d, page %d, cursor on %q", m.tab, m.histPage, m.commits[m.histCursor].Subject)
	}
	if len(m.back) != 0 || !strings.Contains(plainView(m), "esc back") {
		t.Errorf("back stack not emptied (%d) or footer wrong:\n%s", len(m.back), plainView(m))
	}
	if !leaves(m, "esc") {
		t.Error("esc with nothing to go back to does not leave the screen")
	}
}

// TestBackKeepsPinnedCommit moves the branch while another commit is shown,
// and checks that going back shows the commit the branch was left at.
func TestBackKeepsPinnedCommit(t *testing.T) {
	var b *git_util.Builder
	m := newModel(t, func(fs billy.Filesystem) error {
		b = git_util.LinearHistory(fs, "repo")
		return b.Err()
	}, metadata.Repo{Name: "linear", Path: "repo"})
	pinned := m.rev

	m = switchTo(m, tabHistory)
	m = press(historyCursorOn(t, m, "add main"), "enter")
	if err := b.Write("late.txt", "late\n").Commit("pushed meanwhile").Err(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	m = press(m, "esc")
	if m.rev != pinned || m.tipCommit.Subject != "print greeting" {
		t.Errorf("went back to %s (%q), want the commit it was left at", m.rev, m.tipCommit.Subject)
	}
}

// TestBackStack goes two commits deep and back out one at a time.
func TestBackStack(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	tip := m.rev

	m = press(historyCursorOn(t, m, "expand readme"), "enter")
	middle := m.rev
	m = switchTo(m, tabHistory)
	m = press(historyCursorOn(t, m, "initial commit"), "enter")
	if len(m.back) != 2 {
		t.Fatalf("back stack holds %d revisions, want 2", len(m.back))
	}

	if m = press(m, "esc"); m.rev != middle || m.tab != tabHistory {
		t.Errorf("first esc: rev %s tab %d, want %s in History", m.rev, m.tab, middle)
	}
	if m = press(m, "esc"); m.rev != tip || m.ref.Kind != git.RefBranch {
		t.Errorf("second esc: ref %+v at %s, want the branch at %s", m.ref, m.rev, tip)
	}
	if !leaves(m, "esc") {
		t.Error("third esc does not leave the screen")
	}
}

// TestBackLimit checks that the stack keeps only the newest backLimit
// revisions.
func TestBackLimit(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	hashes := []string{m.commits[1].Hash, m.commits[2].Hash}
	for i := range backLimit + 5 {
		m = run(m.jumpTo(git.CommitRef(hashes[i%2])))
	}
	if len(m.back) != backLimit {
		t.Errorf("back stack holds %d revisions, want %d", len(m.back), backLimit)
	}
	if m.back[0].ref.Kind != git.RefCommit {
		t.Errorf("oldest entry is %+v; the branch should have been dropped", m.back[0].ref)
	}
}

// TestPickerSelectionGoesOnStack switches to a tag through the picker and
// checks that esc returns to the branch.
func TestPickerSelectionGoesOnStack(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.LinearHistory(fs, "repo").Tag("v1").Write("f.txt", "1\n").Commit("after tag").Err()
	}, metadata.Repo{Name: "tagged", Path: "repo"})
	branch := m.ref

	m = press(m, "b")
	for i, r := range m.picker.refs {
		if r.Kind == git.RefTag {
			m.picker.cursor = i
		}
	}
	m = press(m, "enter")
	if m.ref.Full != "refs/tags/v1" || len(m.back) != 1 {
		t.Fatalf("ref %+v, back %d; want the tag with the branch on the stack", m.ref, len(m.back))
	}
	if m = press(m, "esc"); m.ref != branch {
		t.Errorf("esc returned to %+v, want %+v", m.ref, branch)
	}

	// Re-selecting the ref already shown does not add to the stack.
	m = press(m, "b", "enter")
	if len(m.back) != 0 {
		t.Errorf("re-selecting the current ref pushed it (%d entries)", len(m.back))
	}
}

// TestQLeaves checks that q goes straight back to the list, even with
// revisions to go back to and from the picker.
func TestQLeaves(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	m = press(historyCursorOn(t, m, "add main"), "enter")
	if !leaves(m, "q") {
		t.Error("q does not leave the screen")
	}
	if !leaves(press(m, "b"), "q") {
		t.Error("q in the picker does not leave the screen")
	}
}

// TestControlRowNotesRefKind checks the note after the ref name: the kind and
// the commit a branch is pinned to.
func TestControlRowNotesRefKind(t *testing.T) {
	m := newLinearModel(t)
	want := m.ref.Name + " (branch -> " + shortHash(m.rev) + ")  print greeting"
	if row := lineWith(m, "(branch"); !strings.HasPrefix(row, want) {
		t.Errorf("control row = %q, want it to start with %q", row, want)
	}
}
