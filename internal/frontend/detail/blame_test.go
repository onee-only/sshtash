// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func newMultiAuthorModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.MultiAuthor), metadata.Repo{Name: "poem", Path: "repo"})
}

// hashOf is the short hash of the commit with the given subject, from the
// pinned revision's history.
func hashOf(t *testing.T, m Model, subject string) string {
	t.Helper()
	it, err := m.git.Log(context.Background(), m.rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	commits, err := it.Next(context.Background(), 100)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	for _, c := range commits {
		if c.Subject == subject {
			return git.ShortHash(c.Hash)
		}
	}
	t.Fatalf("no commit %q", subject)
	return ""
}

// TestBlameColumn checks a shows, left of the line numbers, the commit that
// last changed each run of lines, and a second a hides it.
func TestBlameColumn(t *testing.T) {
	m := openPath(t, newMultiAuthorModel(t), "poem.txt")
	if strings.Contains(plainView(m), "Alice") {
		t.Fatal("blame shown before a")
	}

	m = drive.Press(m, "a")
	if !m.file.blamed || m.blaming != "" {
		t.Fatalf("blamed %v, blaming %q; want the blame applied and nothing running", m.file.blamed, m.blaming)
	}
	for _, c := range []struct{ text, subject, author string }{
		{"line one", "alice writes the poem", "Alice"},
		{"line two edited by bob", "bob edits line two", "Bob"},
		{"line three", "alice writes the poem", "Alice"},
		{"line four", "alice appends line four", "Alice"},
	} {
		l := lineWith(m, "│ "+c.text)
		if !strings.HasPrefix(l, hashOf(t, m, c.subject)+" "+c.author) || !strings.Contains(l, "│ ") {
			t.Errorf("%q row = %q, want it led by %s's commit", c.text, l, c.author)
		}
	}
	if footer := lineWith(m, "esc/q close"); !strings.Contains(footer, "a no blame") {
		t.Errorf("hints = %q, want a no blame", footer)
	}

	m = drive.Press(m, "a")
	if strings.Contains(plainView(m), "Alice") || !strings.HasPrefix(lineWith(m, "line one"), "1 │ ") {
		t.Errorf("second a left the blame shown:\n%s", plainView(m))
	}
}

// TestBlameRunsGroupLines checks only the first line of a run of lines from
// one commit is labelled, and the rest of the run hangs off it on a guide.
func TestBlameRunsGroupLines(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = drive.Press(openPath(t, m, "main.go"), "a")
	greeting := hashOf(t, m, "print greeting")
	if l := lineWith(m, "func main() {"); !strings.HasPrefix(l, greeting) {
		t.Errorf("first line of the run = %q, want it labelled %s", l, greeting)
	}
	m = drive.Press(m, "G") // the cursor would label the first line otherwise kept
	guide := strings.Repeat(" ", blameWidth(false)-len(" │ ")-1) + " │ "
	if l := lineWith(m, `println("hi")`); !strings.HasPrefix(l, "│"+guide) {
		t.Errorf("middle line of the run = %q, want the guide", l)
	}
	m = drive.Press(m, "k")
	if l := lineWith(m, "5 │ }"); !strings.HasPrefix(l, "└"+guide) {
		t.Errorf("last line of the run = %q, want the guide's end", l)
	}
}

// TestBlameOffForOtherFile checks blame goes off when another file is opened.
func TestBlameOffForOtherFile(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "crlf.txt")
	m = drive.Press(m, "a", "esc")
	m = openPath(t, m, "src/main.go")
	if m.file.blame || m.blameShown() {
		t.Fatal("blame still on for the next file")
	}
	if l := lineWith(m, "package main"); !strings.HasPrefix(l, "1 │") {
		t.Errorf("next file has a blame column: %q", l)
	}
}

// TestBlameCursor checks the arrows move a cursor over the lines while blame
// is shown, its line showing its commit even inside a run, and the view
// follows it.
func TestBlameCursor(t *testing.T) {
	m := drive.Press(openPath(t, newMultiAuthorModel(t), "poem.txt"), "a")
	if m.file.line != 0 {
		t.Fatalf("cursor on line %d, want the top line", m.file.line)
	}
	m = drive.Press(m, "j", "j")
	if m.file.line != 2 {
		t.Fatalf("cursor on line %d after j j, want 2", m.file.line)
	}
	// Line three is in the run that starts on line one, so only the cursor
	// labels it.
	if l := lineWith(m, "│ line three"); !strings.HasPrefix(l, hashOf(t, m, "alice writes the poem")+" Alice") {
		t.Errorf("cursor row = %q, want its commit", l)
	}
	if l := lineWith(m, "│ line one"); !strings.HasPrefix(l, hashOf(t, m, "alice writes the poem")) {
		t.Errorf("first row = %q, still want the run's label", l)
	}
	if m = drive.Press(m, "k", "k", "k"); m.file.line != 0 {
		t.Errorf("cursor on line %d past the top, want 0", m.file.line)
	}
	if footer := lineWith(m, "esc/q close"); !strings.Contains(footer, "enter open commit") || !strings.Contains(footer, "↑/↓ line") {
		t.Errorf("hints = %q, want the cursor's keys", footer)
	}

	m = openPath(t, newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"}), "kept.txt")
	m = drive.Press(jumpToTag(t, m), "a", "G") // 100 lines at the tag
	if m.file.line != 99 || !strings.Contains(plainView(m), "100 │ ") {
		t.Errorf("G: cursor on line %d, want the last one in view:\n%s", m.file.line, plainView(m))
	}
	if m = drive.Press(m, "g"); m.file.line != 0 || m.fileVP.YOffset() != 0 {
		t.Errorf("g: cursor on line %d at offset %d, want the top", m.file.line, m.fileVP.YOffset())
	}
}

// TestBlameOpensCommit checks enter on a line moves to the commit that last
// changed it, showing the same file with blame on and the cursor kept, and
// that going back restores the blamed file as it was.
func TestBlameOpensCommit(t *testing.T) {
	m := drive.Press(openPath(t, newMultiAuthorModel(t), "poem.txt"), "a", "j")
	head := m.rev
	bob := hashOf(t, m, "bob edits line two")
	m = drive.Press(m, "enter")
	if git.ShortHash(m.rev) != bob || m.file.path != "poem.txt" || !m.fileLoaded() {
		t.Fatalf("at %s with %q open (loaded %v), want poem.txt at bob's commit %s", git.ShortHash(m.rev), m.file.path, m.fileLoaded(), bob)
	}
	if !m.blameShown() || !m.file.blamed || m.file.line != 1 {
		t.Fatalf("blame shown %v blamed %v, cursor %d; want blame on and the cursor on line 1", m.blameShown(), m.file.blamed, m.file.line)
	}
	if strings.Contains(plainView(m), "line four") {
		t.Error("the file shows a line added after the commit")
	}

	// Bob's commit is the one shown now: nowhere to go.
	if m = drive.Press(m, "space"); git.ShortHash(m.rev) != bob || !strings.Contains(lineWith(m, "/poem.txt"), "Already at "+bob) {
		t.Errorf("space on the shown commit: at %s, path line %q", git.ShortHash(m.rev), lineWith(m, "/poem.txt"))
	}

	m = drive.Press(m, "esc", "esc")
	if m.rev != head || m.file.path != "poem.txt" || !m.blameShown() || m.file.line != 1 {
		t.Errorf("back at %s with %q, blame %v, cursor %d; want the blamed file as left", git.ShortHash(m.rev), m.file.path, m.blameShown(), m.file.line)
	}
}

// TestBlameNarrow checks a narrow screen leaves out the author, and widening
// it brings the author back.
func TestBlameNarrow(t *testing.T) {
	m := drive.Press(openPath(t, newMultiAuthorModel(t), "poem.txt"), "a")
	m, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	l := lineWith(m, "line one")
	if strings.Contains(l, "Alice") || !strings.HasPrefix(l, hashOf(t, m, "alice writes the poem")+" 20") {
		t.Errorf("narrow row = %q, want the hash and the date only", l)
	}
	m, _ = m.Update(tea.WindowSizeMsg{Width: 100, Height: 30})
	if l := lineWith(m, "line one"); !strings.Contains(l, "Alice") {
		t.Errorf("widened row = %q, want the author back", l)
	}
}

// TestBlameWrapped checks wrapped continuation rows of a line inside a run
// carry the run's guide on.
func TestBlameWrapped(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "src/long.txt"), "a", "w")
	want := "│" + strings.Repeat(" ", blameWidth(false)-len(" │ ")-1) + " │   │ "
	var found bool
	for _, l := range strings.Split(plainView(m), "\n") {
		found = found || strings.HasPrefix(l, want)
	}
	if !found {
		t.Errorf("no continuation line under a blank blame label:\n%s", plainView(m))
	}
}

// TestBlameNotText checks a on a file that is not text only explains, until
// the next key.
func TestBlameNotText(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "image.bin"), "a")
	if m.file.blame {
		t.Error("a turned blame on for a binary file")
	}
	if !strings.Contains(lineWith(m, "/image.bin"), "No blame for a binary file.") {
		t.Errorf("path line = %q, want a note", lineWith(m, "/image.bin"))
	}
	if m = drive.Press(m, "j"); strings.Contains(plainView(m), "No blame") {
		t.Error("the note outlived the next key")
	}
	if footer := lineWith(m, "esc/q close"); strings.Contains(footer, "blame") {
		t.Errorf("binary hints = %q, want no blame", footer)
	}
}

// TestBlameShowsMarkdownSource checks a on rendered Markdown switches to the
// source, where the column is.
func TestBlameShowsMarkdownSource(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "docs/guide.md"), "r", "a")
	if m.file.rendered || !m.blameShown() || !strings.Contains(plainView(m), "*emphasis*") {
		t.Fatalf("rendered %v shown %v; want the source with blame:\n%s", m.file.rendered, m.blameShown(), plainView(m))
	}
	// Rendering is not offered until blame is off.
	if m = drive.Press(m, "r"); m.file.rendered || !m.blameShown() || !strings.Contains(lineWith(m, "/docs/guide.md"), "Turn blame off (a) first.") {
		t.Errorf("r with blame on: rendered %v, blame %v; want a note only", m.file.rendered, m.blameShown())
	}
	if footer := lineWith(m, "esc/q close"); strings.Contains(footer, "r render") || strings.Contains(footer, "r source") {
		t.Errorf("hints with blame on = %q, want no r", footer)
	}
	if m = drive.Press(m, "a", "r"); !m.file.rendered {
		t.Error("r with blame off did not render")
	}
}

// TestBlameFollowsRevision checks a file kept open across a ref change is
// blamed again at the new revision.
func TestBlameFollowsRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = drive.Press(openPath(t, m, "kept.txt"), "a")
	second := m.file.hunks
	m = jumpToTag(t, m)
	if !m.file.blamed || len(m.file.hunks) != 1 || m.file.hunks[0].Count != 100 || m.file.hunks[0].Commit == second[0].Commit {
		t.Fatalf("hunks at the tag = %+v, want all 100 lines from the first commit", m.file.hunks)
	}
}

// TestBlameStaleReply checks a blame arriving for a file no longer open, or
// after blame was turned off, is dropped.
func TestBlameStaleReply(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	m, cmd := m.Update(drive.Key("a"))
	late := drive.Replies(cmd)
	if len(late) == 0 {
		t.Fatal("no blame started")
	}

	other := drive.Press(cursorOn(t, drive.Press(m, "esc"), "src/long.txt"), "enter", "a")
	for _, msg := range late {
		other = drive.Send(other, msg)
	}
	lines := 0
	for _, h := range other.file.hunks {
		lines += h.Count
	}
	if other.file.path != "src/long.txt" || lines != 3 {
		t.Errorf("blame of %s covers %d lines, want long.txt's 3", other.file.path, lines)
	}

	m = drive.Press(m, "a") // off again, before the blame arrived
	for _, msg := range late {
		m = drive.Send(m, msg)
	}
	if m.file.blamed {
		t.Error("a blame arriving after blame was turned off was applied")
	}
}

// TestBlameCancelled checks turning blame off, and leaving the screen, cancel
// the running blame.
func TestBlameCancelled(t *testing.T) {
	m := openPath(t, newMultiAuthorModel(t), "poem.txt")
	m.file.blame = true
	m.layoutFile(true)
	if cmd := m.renderCmds(); cmd == nil || m.blaming == "" {
		t.Fatal("no blame started")
	}
	ctx, cancel := context.WithCancel(context.Background())
	m.blameStop = cancel

	m.file.blame = false
	m.renderCmds()
	if ctx.Err() == nil || m.blaming != "" {
		t.Error("turning blame off left it running")
	}

	m.file.blame = true
	m.renderCmds()
	ctx, cancel = context.WithCancel(context.Background())
	m.blameStop = cancel
	m.leave()
	if ctx.Err() == nil {
		t.Error("leaving the screen left the blame running")
	}
}
