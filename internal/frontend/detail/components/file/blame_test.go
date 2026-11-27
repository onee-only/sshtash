// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// blameCol is how wide the blame column's label is with the author: the
// hash, the author and the date, each followed by a space but the last.
const blameCol = 7 + 1 + 12 + 1 + 10

// guide is the rest of a blame label after a guide mark, and the rule.
var guide = strings.Repeat(" ", blameCol-1) + " │ "

// short is the short hash of the commit with subject among commits.
func short(t *testing.T, commits []git.Commit, subject string) string {
	t.Helper()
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
	r, commits := repo(t, git_util.MultiAuthor)
	h := newHost(t, r).show("poem.txt", commits[0].Hash)
	if strings.Contains(view(h), "Alice") {
		t.Fatal("blame shown before a")
	}

	h = drive.Press(h, "a")
	for _, c := range []struct{ line, subject, author string }{
		{"line one", "alice writes the poem", "Alice"},
		{"line two edited by bob", "bob edits line two", "Bob"},
		{"line three", "alice writes the poem", "Alice"},
		{"line four", "alice appends line four", "Alice"},
	} {
		if l := lineWith(h, "│ "+c.line); !strings.HasPrefix(l, short(t, commits, c.subject)+" "+c.author) {
			t.Errorf("%q row = %q, want it led by %s's commit", c.line, l, c.author)
		}
	}
	if !hasHint(h, "a", "no blame") || !hasHint(h, "enter", "open commit") || !hasHint(h, "↑/↓", "line") || hasHint(h, ":", "find") {
		t.Errorf("hints = %+v", h.m.Hints())
	}
	if place := h.m.Place(); !place.Blame || place.Line != 0 {
		t.Errorf("Place = %+v, want blame on", place)
	}

	if h = drive.Press(h, "a"); strings.Contains(view(h), "Alice") || lineWith(h, "1 │ line one") == "" {
		t.Errorf("second a left the blame shown:\n%s", view(h))
	}
}

// TestBlameRunsGroupLines checks only the first line of a run of lines from
// one commit is labelled, and the rest of the run hangs off it on a guide.
func TestBlameRunsGroupLines(t *testing.T) {
	r, commits := repo(t, git_util.LinearHistory)
	h := drive.Press(newHost(t, r).show("main.go", commits[0].Hash), "a")
	greeting := short(t, commits, "print greeting")
	if l := lineWith(h, "func main() {"); !strings.HasPrefix(l, greeting) {
		t.Errorf("first line of the run = %q, want it labelled %s", l, greeting)
	}
	h = drive.Press(h, "G") // the cursor would label the first line otherwise kept
	if l := lineWith(h, `println("hi")`); !strings.HasPrefix(l, "│"+guide) {
		t.Errorf("middle line of the run = %q, want the guide", l)
	}
	h = drive.Press(h, "k")
	if l := lineWith(h, "5 │ }"); !strings.HasPrefix(l, "└"+guide) {
		t.Errorf("last line of the run = %q, want the guide's end", l)
	}
}

// TestBlameOffForOtherFile checks blame goes off when another file is
// opened, but stays on at another revision of the same file, blamed there.
func TestBlameOffForOtherFile(t *testing.T) {
	r, commits := repo(t, moveFixture)
	h := drive.Press(newHost(t, r).show("kept.txt", commits[0].Hash), "a")
	second := short(t, commits, "second")
	if !strings.HasPrefix(lineWith(h, "changed"), second) {
		t.Fatalf("not blamed: %q", lineWith(h, "changed"))
	}
	if h = h.at(commits[1].Hash); !strings.HasPrefix(lineWith(h, "1 │ one"), short(t, commits, "first")) {
		t.Errorf("at the first commit: %q, want it blamed there", lineWith(h, "1 │ one"))
	}
	if h = h.show("other.txt", commits[1].Hash); hasHint(h, "a", "no blame") || lineWith(h, "1 │ x") != "1 │ x" {
		t.Errorf("blame still on for the next file: %q", lineWith(h, "1 │ x"))
	}
}

// TestBlameCursor checks the arrows move a cursor over the lines while blame
// is shown, its line showing its commit even inside a run, and the view
// follows it.
func TestBlameCursor(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := drive.Press(newHost(t, r).show("poem.txt", commits[0].Hash), "a", "j", "j")
	alice := short(t, commits, "alice writes the poem")
	// Line three is in the run that starts on line one, so only the cursor
	// labels it.
	if l := lineWith(h, "│ line three"); !strings.HasPrefix(l, alice+" Alice") {
		t.Errorf("cursor row = %q, want its commit", l)
	}
	if l := lineWith(h, "│ line one"); !strings.HasPrefix(l, alice) {
		t.Errorf("first row = %q, still want the run's label", l)
	}
	if h = drive.Press(h, "k", "k", "k"); h.m.Place().Line != 0 {
		t.Errorf("cursor on line %d past the top, want 0", h.m.Place().Line)
	}

	r, commits = repo(t, moveFixture)
	h = drive.Press(newHost(t, r).show("kept.txt", commits[1].Hash), "a", "G") // 100 lines
	if h.m.Place().Line != 99 || !strings.Contains(view(h), "100 │ more") {
		t.Errorf("G: cursor on line %d, want the last one in view:\n%s", h.m.Place().Line, view(h))
	}
	for _, c := range []struct {
		key  string
		line int
	}{{"pgup", 69}, {"ctrl+u", 54}, {"ctrl+d", 69}, {"pgdown", 99}, {"g", 0}, {"pgdown", 30}, {"G", 99}} {
		if h = drive.Press(h, c.key); h.m.Place().Line != c.line {
			t.Errorf("%s: cursor on line %d, want %d", c.key, h.m.Place().Line, c.line)
		}
	}
	if h = drive.Press(h, "g"); !strings.HasSuffix(top(h), "  1 │ one") {
		t.Errorf("g: the top line is %q", top(h))
	}
	// Turned on again, the cursor starts on the line at the top: 70 at the
	// bottom of the 30-line view, scrolled up two.
	h = drive.Press(h, "a", "G", "k", "k", "a")
	if h.m.Place().Line != 68 {
		t.Errorf("blame on again: cursor on line %d, want the top line 68", h.m.Place().Line)
	}
}

// TestBlameAsksTheScreen checks enter on a line asks to move to the commit
// that last changed it, where the view was scrolled to, and d for that
// commit's diff; at that commit enter only says so.
func TestBlameAsksTheScreen(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := drive.Press(newHost(t, r).show("poem.txt", commits[0].Hash), "a", "j")
	bob := commits[1].Hash
	if got := drive.Press(h, "enter").last(); got != (file.JumpMsg{Commit: bob}) {
		t.Errorf("enter asked %+v, want bob's commit", got)
	}
	if got := drive.Press(h, "d").last(); got != (file.DiffMsg{Commit: bob, Path: "poem.txt"}) {
		t.Errorf("d asked %+v, want bob's commit's diff", got)
	}

	// The screen moves to bob's commit, keeping the file and blame on.
	h = h.at(bob)
	if !hasHint(h, "a", "no blame") || h.m.Place().Line != 1 || strings.Contains(view(h), "line four") {
		t.Fatalf("at bob's commit: %+v\n%s", h.m.Place(), view(h))
	}
	if h = drive.Press(h, "space"); h.last() != nil || h.notice != "Already at "+git.ShortHash(bob)+"." {
		t.Errorf("space on the shown commit: asked %+v, notice %q", h.asked, h.notice)
	}
	if h = drive.Press(h, "j"); h.notice != "" {
		t.Error("the notice outlived the next key")
	}
}

// TestBlameNarrow checks a narrow screen leaves out the author, and widening
// it brings the author back.
func TestBlameNarrow(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := drive.Press(newHost(t, r).show("poem.txt", commits[0].Hash), "a")
	h.m = h.m.SetSize(60, 30)
	if l := lineWith(h, "line one"); strings.Contains(l, "Alice") || !strings.HasPrefix(l, short(t, commits, "alice writes the poem")+" 20") {
		t.Errorf("narrow row = %q, want the hash and the date only", l)
	}
	if h.m = h.m.SetSize(100, 30); !strings.Contains(lineWith(h, "line one"), "Alice") {
		t.Errorf("widened row = %q, want the author back", lineWith(h, "line one"))
	}
}

// TestBlameWrapped checks wrapped continuation rows of a line inside a run
// carry the run's guide on, and the cursor follows a wrapped line.
func TestBlameWrapped(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "src/long.txt"), "a", "w")
	var found bool
	for _, l := range strings.Split(view(h), "\n") {
		found = found || strings.HasPrefix(l, "│"+guide+"  │ ")
	}
	if !found {
		t.Errorf("no continuation line under the run's guide:\n%s", view(h))
	}
	h.m = h.m.SetSize(100, 3)
	if h = drive.Press(h, "j", "j"); !strings.Contains(view(h), "3 │ end") {
		t.Errorf("the cursor's line is not in view:\n%s", view(h))
	}
}

// TestBlameNotText checks a on a file that is not text only explains.
func TestBlameNotText(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "image.bin"), "a")
	if hasHint(h, "a", "no blame") || h.notice != "No blame for a binary file." || !strings.HasSuffix(bar(h), "  No blame for a binary file.") {
		t.Errorf("path line = %q, want a note only", bar(h))
	}
}

// TestBlameShowsMarkdownSource checks a on rendered Markdown switches to the
// source, where the column is, and r and : say blame is in the way.
func TestBlameShowsMarkdownSource(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "docs/guide.md"), "r", "a")
	if !strings.Contains(view(h), "*emphasis*") || !hasHint(h, "a", "no blame") {
		t.Fatalf("want the source with blame:\n%s", view(h))
	}
	for _, k := range []string{"r", ":"} {
		if h = drive.Press(h, k); !strings.Contains(view(h), "*emphasis*") || h.m.Finding() || h.notice != "Turn blame off (a) first." {
			t.Errorf("%s with blame on: finding %v, notice %q; want a note only", k, h.m.Finding(), h.notice)
		}
	}
	if hasHint(h, "r", "render") || hasHint(h, "r", "source") {
		t.Errorf("hints with blame on = %+v, want no r", h.m.Hints())
	}
	if h = drive.Press(h, "a", "r"); strings.Contains(view(h), "*emphasis*") {
		t.Error("r with blame off did not render")
	}
}

// TestFindAndBlameExclusive checks finding turns blame off, and turning
// blame on clears the find.
func TestFindAndBlameExclusive(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := findFor(newHost(t, r).show("poem.txt", commits[0].Hash), "line")
	if where(h) != "1/4" {
		t.Fatalf("find: %q", where(h))
	}
	if h = drive.Press(h, "a"); !hasHint(h, "a", "no blame") || where(h) != "" {
		t.Errorf("a with a find: %q; want blame on and the find cleared", bar(h))
	}
	h = findFor(drive.Press(h, "a"), "line")
	h = drive.Press(h, "a")
	if h = findFor(drive.Press(h, "a"), "one"); hasHint(h, "a", "no blame") || where(h) != "1/1" {
		t.Errorf("finding after blame: %q", bar(h))
	}
}

// blockingBlames holds every blame until its context is done or it is
// released, and reports how each ended.
type blockingBlames struct {
	*git.Repository
	release chan struct{}
	ended   chan error
}

func (b *blockingBlames) Blame(ctx context.Context, rev, p string) ([]git.BlameHunk, error) {
	select {
	case <-ctx.Done():
		b.ended <- ctx.Err()
		return nil, ctx.Err()
	case <-b.release:
		b.ended <- nil
		return b.Repository.Blame(ctx, rev, p)
	}
}

// TestBlameRunning checks the path line says the blame is running, and each
// way of no longer showing it cancels it.
func TestBlameRunning(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	for name, move := range map[string]func(host) host{
		"turned off":       func(h host) host { return drive.Press(h, "a") },
		"closing":          func(h host) host { h.m = h.m.Close(); return h.work() },
		"another file":     func(h host) host { h.m = h.m.Open("x"); return h.work() },
		"another revision": func(h host) host { h.m = h.m.Unload(); return h.work() },
	} {
		b := &blockingBlames{Repository: r, release: make(chan struct{}), ended: make(chan error, 4)}
		h := newHost(t, b).show("poem.txt", commits[0].Hash)
		h, cmd := h.Update(drive.Key("a"))
		if !strings.HasSuffix(bar(h), "  blaming…") {
			t.Errorf("%s: path line %q while blaming", name, bar(h))
		}
		go cmd()
		move(h)
		if err := ending(t, b.ended, b.release); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: the blame ended with %v", name, err)
		}
		close(b.release)
	}
}

// TestBlameStaleReply checks a blame arriving for a file no longer open, or
// after blame was turned off, is dropped.
func TestBlameStaleReply(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	h := newHost(t, r).show("src/main.go", commits[0].Hash)
	h, cmd := h.Update(drive.Key("a"))
	late := drive.Replies(cmd)

	other := drive.Press(h.show("src/long.txt", commits[0].Hash), "a")
	shown := view(other)
	for _, msg := range late {
		other = drive.Send(other, msg)
	}
	if view(other) != shown {
		t.Errorf("main.go's blame was shown over long.txt:\n%s", view(other))
	}

	h = drive.Press(h, "a") // off again, before the blame arrived
	for _, msg := range late {
		h = drive.Send(h, msg)
	}
	// On again, the blame is still to come.
	if h, _ = h.Update(drive.Key("a")); !strings.HasSuffix(bar(h), "blaming…") {
		t.Errorf("a blame arriving after blame was turned off was kept: %q", bar(h))
	}
}

// failingBlames fails every blame.
type failingBlames struct{ *git.Repository }

func (failingBlames) Blame(context.Context, string, string) ([]git.BlameHunk, error) {
	return nil, errors.New("history unreadable")
}

// TestBlameFailed checks a failed blame says why on the path line.
func TestBlameFailed(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := drive.Press(newHost(t, failingBlames{r}).show("poem.txt", commits[0].Hash), "a")
	if !strings.HasSuffix(bar(h), "  blame failed: history unreadable") {
		t.Errorf("path line = %q", bar(h))
	}
}
