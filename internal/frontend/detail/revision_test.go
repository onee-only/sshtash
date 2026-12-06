// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// leaves reports whether pressing key asks the parent to go back to the list.
func leaves(m Model, key string) bool {
	_, cmd := m.Update(drive.Key(key))
	if cmd == nil {
		return false
	}
	_, ok := cmd().(BackMsg)
	return ok
}

// commitsOf is the pinned revision's history, newest first.
func commitsOf(t *testing.T, m Model) []git.Commit {
	t.Helper()
	walk, err := m.git.Log(context.Background(), m.rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	defer walk.Close()
	commits, err := walk.Next(context.Background(), 1000)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	return commits
}

// historyCursor is the History row under the cursor, as shown.
func historyCursor(m Model) string {
	for _, l := range strings.Split(plainView(m), "\n") {
		if strings.HasPrefix(l, "> ") {
			return strings.TrimRight(l, " ")
		}
	}
	return ""
}

// historyCursorOn moves the History cursor, by keys, onto the commit with
// subject on the page shown.
func historyCursorOn(t *testing.T, m Model, subject string) Model {
	t.Helper()
	var want string
	for _, c := range commitsOf(t, m) {
		if c.Subject == subject {
			want = c.Hash
		}
	}
	m = drive.Press(m, strings.Split(strings.Repeat("k", history.PageSize), "")...)
	for range history.PageSize {
		if m.history.Place().Commit == want {
			return m
		}
		m = drive.Press(m, "j")
	}
	t.Fatalf("no commit %q on the History page", subject)
	return m
}

// typeHash opens the picker's hash input, types s and presses enter.
func typeHash(m Model, s string) Model {
	m = drive.Press(m, "b", ":")
	for _, r := range s {
		m = drive.Press(m, string(r))
	}
	return drive.Press(m, "enter")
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
		want := m.history.Place().Commit

		m = drive.Press(m, key)
		if m.ref.Kind != git.RefCommit || m.rev != want {
			t.Fatalf("%s: ref %+v pinned to %s, want the commit %s", key, m.ref, m.rev, want)
		}
		if m.tab != tabCode {
			t.Errorf("%s: tab = %d, want Code", key, m.tab)
		}
		// The initial commit has only the README.
		if e, _ := m.code.Selected(); e.Path != "README.md" || drive.Press(m, "j").code.Place().Entry != "README.md" {
			t.Errorf("%s: Code lists more than the initial commit's README:\n%s", key, plainView(m))
		}
		row := lineWith(m, "(commit)")
		if !strings.HasPrefix(row, git.ShortHash(want)+" (commit)  initial commit") {
			t.Errorf("%s: control row = %q", key, row)
		}
		if strings.Count(row, git.ShortHash(want)) != 1 {
			t.Errorf("%s: control row repeats the hash: %q", key, row)
		}
	}
}

// TestHistoryOpenShownCommit presses enter on the commit already shown, which
// does nothing.
func TestHistoryOpenShownCommit(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	ref := m.ref
	m = drive.Press(m, "enter")
	if m.ref != ref || m.tab != tabHistory || len(m.back) != 0 {
		t.Errorf("enter on the tip commit moved: ref %+v, tab %d, back %d", m.ref, m.tab, len(m.back))
	}
}

// TestBackRestoresRevision opens a commit from a later History page and
// checks that esc returns to the branch on that page, cursor and all.
func TestBackRestoresRevision(t *testing.T) {
	m := switchTo(newLinearModel(t, func(m *Model) { m.history = m.history.WithPageSize(2) }), tabHistory)
	branch, pinned := m.ref, m.rev

	m = drive.Press(m, "l")
	m = historyCursorOn(t, m, "initial commit")
	m = drive.Press(m, "enter")
	// Browse the opened commit's history too, so going back has to reload
	// the branch's page rather than find it still in place.
	m = switchTo(m, tabHistory)
	if !strings.Contains(plainView(m), "esc/q prev rev") {
		t.Errorf("footer does not offer going back; got:\n%s", plainView(m))
	}

	m = drive.Press(m, "esc")
	if m.ref != branch || m.rev != pinned {
		t.Fatalf("esc returned to %+v at %s, want %+v at %s", m.ref, m.rev, branch, pinned)
	}
	if m.tab != tabHistory || m.history.Place().Page != 1 || !strings.Contains(historyCursor(m), "initial commit") {
		t.Errorf("History not restored: tab %d, %+v, cursor on %q", m.tab, m.history.Place(), historyCursor(m))
	}
	if len(m.back) != 0 || !strings.Contains(plainView(m), "esc/q back") {
		t.Errorf("back stack not emptied (%d) or footer wrong:\n%s", len(m.back), plainView(m))
	}
	if !leaves(m, "esc") {
		t.Error("esc with nothing to go back to does not leave the screen")
	}
}

// TestHistoryPlaceForgottenOnPin checks a History place restored by going
// back is forgotten once another revision is pinned before the tab is shown:
// that revision's History starts at the top.
func TestHistoryPlaceForgottenOnPin(t *testing.T) {
	m := switchTo(newLinearModel(t, func(m *Model) { m.history = m.history.WithPageSize(2) }), tabHistory)
	m = switchTo(drive.Press(m, "l"), tabCode) // History left on page 2
	commits := commitsOf(t, m)
	m = typeHash(m, commits[1].Hash[:8])
	m = drive.Press(m, "esc") // back on the branch, in Code, History to resume on page 2
	if m.tab != tabCode || len(m.back) != 0 {
		t.Fatalf("after esc: tab %d, back %d", m.tab, len(m.back))
	}
	m = switchTo(typeHash(m, commits[1].Hash[:8]), tabHistory)
	if p := m.history.Place(); p != (history.Place{Commit: commits[1].Hash}) {
		t.Errorf("History at %+v, want the commit's first page", p)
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
	m = drive.Press(historyCursorOn(t, m, "add main"), "enter")
	if err := b.Write("late.txt", "late\n").Commit("pushed meanwhile").Err(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	m = drive.Press(m, "esc")
	if m.rev != pinned || m.tipCommit.Subject != "print greeting" {
		t.Errorf("went back to %s (%q), want the commit it was left at", m.rev, m.tipCommit.Subject)
	}
}

// TestBackStack goes two commits deep and back out one at a time.
func TestBackStack(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	tip := m.rev

	m = drive.Press(historyCursorOn(t, m, "expand readme"), "enter")
	middle := m.rev
	m = switchTo(m, tabHistory)
	m = drive.Press(historyCursorOn(t, m, "initial commit"), "enter")
	if len(m.back) != 2 {
		t.Fatalf("back stack holds %d revisions, want 2", len(m.back))
	}

	if m = drive.Press(m, "esc"); m.rev != middle || m.tab != tabHistory {
		t.Errorf("first esc: rev %s tab %d, want %s in History", m.rev, m.tab, middle)
	}
	if m = drive.Press(m, "esc"); m.rev != tip || m.ref.Kind != git.RefBranch {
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
	commits := commitsOf(t, m)
	hashes := []string{commits[1].Hash, commits[2].Hash}
	for i := range backLimit + 5 {
		m = drive.Run(m.jumpTo(git.CommitRef(hashes[i%2])))
	}
	if len(m.back) != backLimit {
		t.Errorf("back stack holds %d revisions, want %d", len(m.back), backLimit)
	}
	if m.back[0].ref.Kind != git.RefCommit {
		t.Errorf("oldest entry is %+v; the branch should have been dropped", m.back[0].ref)
	}
}

// TestPickerSelectionGoesOnStack switches to a tag through the picker (with
// space, which selects like enter) and checks that esc returns to the branch.
func TestPickerSelectionGoesOnStack(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.LinearHistory(fs, "repo").Tag("v1").Write("f.txt", "1\n").Commit("after tag").Err()
	}, metadata.Repo{Name: "tagged", Path: "repo"})
	branch := m.ref

	m = drive.Press(pickWhere(t, drive.Press(m, "b"), isTag), "space")
	if m.ref.Full != "refs/tags/v1" || len(m.back) != 1 {
		t.Fatalf("ref %+v, back %d; want the tag with the branch on the stack", m.ref, len(m.back))
	}
	if m = drive.Press(m, "esc"); m.ref != branch {
		t.Errorf("esc returned to %+v, want %+v", m.ref, branch)
	}

	// Re-selecting the ref already shown does not add to the stack.
	m = drive.Press(m, "b", "enter")
	if len(m.back) != 0 {
		t.Errorf("re-selecting the current ref pushed it (%d entries)", len(m.back))
	}
}

// TestBackRestoresCodeDirectory leaves a subdirectory for another commit and
// checks that going back reopens it with the cursor where it was.
func TestBackRestoresCodeDirectory(t *testing.T) {
	var parent string
	m := newModel(t, func(fs billy.Filesystem) error {
		b := git_util.FileTree(fs, "repo")
		parent = b.Head().String()
		return b.Write("extra.txt", "x\n").Commit("add extra").Err()
	}, metadata.Repo{Name: "tree", Path: "repo"})

	m = enterPath(t, m, "docs")
	top, _ := m.code.Selected()
	m = drive.Press(m, "j", "j", "j", "j", "j", "j", "j", "j")
	want, _ := m.code.Selected()
	if want.Path == top.Path {
		t.Fatalf("docs/ lists only %s; the cursor needs somewhere other than the top", top.Path)
	}

	m = typeHash(m, parent[:8])
	if m.rev != parent || m.tab != tabCode || m.code.Dir() != "" {
		t.Fatalf("hash jump: rev %s tab %d dir %q; want %s in Code at the root", m.rev, m.tab, m.code.Dir(), parent)
	}

	m = drive.Press(m, "esc")
	got, _ := m.code.Selected()
	if m.tab != tabCode || m.code.Dir() != "docs" || got.Path != want.Path {
		t.Errorf("Code not restored: tab %d dir %q cursor %q; want docs, cursor %q", m.tab, m.code.Dir(), got.Path, want.Path)
	}
}

// TestBackRestoresSameDirectory goes back to a revision from another that
// shows the same directory, and checks the cursor is restored on the
// revision gone back to, not lost on the listing left.
func TestBackRestoresSameDirectory(t *testing.T) {
	var parent string
	m := newModel(t, func(fs billy.Filesystem) error {
		b := git_util.FileTree(fs, "repo")
		parent = b.Head().String()
		return b.Write("docs/zz.md", "x\n").Commit("add to docs").Err()
	}, metadata.Repo{Name: "tree", Path: "repo"})
	m = drive.Press(enterPath(t, m, "docs"), "j")
	want, _ := m.code.Selected()

	m = enterPath(t, typeHash(m, parent[:8]), "docs") // the same directory at the parent
	if m = drive.Press(m, "esc"); m.code.Place() != (code.Place{Dir: "docs", Entry: want.Path}) {
		t.Errorf("back at %+v, want docs on %s", m.code.Place(), want.Path)
	}
}

// TestNewRefStartsAtRoot checks another ref lists its root, while the same
// ref picked again keeps the directory.
func TestNewRefStartsAtRoot(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.FileTree(fs, "repo").Tag("v1").Err()
	}, metadata.Repo{Name: "tree", Path: "repo"})
	m = enterPath(t, m, "docs")
	if m = drive.Press(pickWhere(t, drive.Press(m, "b"), isBranch), "enter"); m.code.Dir() != "docs" {
		t.Errorf("the same branch again: in %q, want docs", m.code.Dir())
	}
	if m = drive.Press(pickWhere(t, drive.Press(m, "b"), isTag), "enter"); m.code.Dir() != "" {
		t.Errorf("the tag: in %q, want the root", m.code.Dir())
	}
}

// TestPickerHashInput types bad input into the picker's hash field, then a
// good prefix.
func TestPickerHashInput(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	commits := commitsOf(t, m)
	initial := commits[len(commits)-1].Hash
	m = switchTo(m, tabReadme)

	m = typeHash(m, "xyz")
	if !m.picker.Typing() || !strings.Contains(plainView(m), "not a commit hash") {
		t.Fatalf("bad hash not reported in the open picker; got:\n%s", plainView(m))
	}
	m = typeHash(drive.Press(m, "esc", "esc"), "0000000")
	if !strings.Contains(plainView(m), "no commit matches") {
		t.Errorf("unknown hash not reported; got:\n%s", plainView(m))
	}

	// While typing, picker and screen keys are text: "b" does not close
	// the picker and "q" does not leave.
	m = drive.Press(m, "b")
	if box := ansi.Strip(m.picker.View()); !m.picker.Typing() || !strings.Contains(box, "0000000b") {
		t.Errorf("b while typing: typing %v, picker:\n%s", m.picker.Typing(), box)
	}
	if leaves(m, "q") {
		t.Error("q while typing left the screen")
	}

	// esc leaves the input, then the picker.
	if m = drive.Press(m, "esc"); !m.picker.IsOpen() || m.picker.Typing() {
		t.Fatalf("esc: picker open %v, typing %v; want the ref list", m.picker.IsOpen(), m.picker.Typing())
	}
	if m = drive.Press(m, "esc"); m.picker.IsOpen() {
		t.Fatal("second esc did not close the picker")
	}

	m = typeHash(m, strings.ToUpper(initial[:6]))
	if m.picker.IsOpen() || m.ref.Kind != git.RefCommit || m.rev != initial {
		t.Fatalf("hash jump: picker open %v, ref %+v at %s; want %s", m.picker.IsOpen(), m.ref, m.rev, initial)
	}
	if m.tab != tabReadme {
		t.Errorf("hash jump changed the tab to %d", m.tab)
	}
}

// TestStaleHashReplyIgnored cancels a hash lookup and checks that its late
// reply does not move the screen.
func TestStaleHashReplyIgnored(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	commits := commitsOf(t, m)
	initial := commits[len(commits)-1].Hash

	m = drive.Press(m, "b", ":")
	m = drive.Press(m, strings.Split(initial[:8], "")...)
	m, cmd := m.Update(drive.Key("enter"))
	reply := cmd()
	m = drive.Press(m, "esc", "esc")
	m, _ = m.Update(reply)
	if m.ref.Kind == git.RefCommit || len(m.back) != 0 {
		t.Errorf("a cancelled lookup moved the screen to %+v", m.ref)
	}
}

// TestQGoesBack checks q goes back a step like esc: it closes the picker,
// then returns to the previous revision, and only then leaves the screen.
func TestQGoesBack(t *testing.T) {
	m := switchTo(newLinearModel(t), tabHistory)
	tip := m.rev
	m = drive.Press(historyCursorOn(t, m, "add main"), "enter")
	if m = drive.Press(m, "b", "q"); m.picker.IsOpen() || m.closed || len(m.back) != 1 {
		t.Fatalf("q in the picker: open %v, closed %v, back %d; want only the picker closed", m.picker.IsOpen(), m.closed, len(m.back))
	}
	if leaves(m, "q") {
		t.Fatal("q with a revision to go back to left the screen")
	}
	if m = drive.Press(m, "q"); m.rev != tip || len(m.back) != 0 {
		t.Errorf("q went back to %s with %d left, want the tip", m.rev, len(m.back))
	}
	if !leaves(m, "q") {
		t.Error("q with nothing to go back to does not leave the screen")
	}
}

// TestControlRowNotesRefKind checks the note after the ref name: the kind and
// the commit a branch is pinned to.
func TestControlRowNotesRefKind(t *testing.T) {
	m := newLinearModel(t)
	want := m.ref.Name + " (branch -> " + git.ShortHash(m.rev) + ")  print greeting"
	if row := lineWith(m, "(branch"); !strings.HasPrefix(row, want) {
		t.Errorf("control row = %q, want it to start with %q", row, want)
	}
}

// TestHashBoxBesideRefList checks that the commit hash box opens to the right
// of the ref list, its title on the row of the Branches header and the input
// below it.
func TestHashBoxBesideRefList(t *testing.T) {
	m := drive.Press(newLinearModel(t), "b", ":", "a", "b", "c")
	lines := strings.Split(plainView(m), "\n")
	for i, l := range lines {
		if !strings.Contains(l, "Branches") {
			continue
		}
		if !strings.Contains(l, "Commit") || strings.Index(l, "Commit") < strings.Index(l, "Branches") {
			t.Errorf("hash box title not beside the Branches header: %q", l)
		}
		if next := lines[i+1]; !strings.Contains(next, "> "+m.ref.Name) || !strings.Contains(next, "abc") {
			t.Errorf("input not below the title, beside the first ref: %q", next)
		}
		return
	}
	t.Fatalf("no Branches header; got:\n%s", plainView(m))
}
