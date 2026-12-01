// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file_test

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// findFor opens the find input, replaces the query it is seeded with by q
// and presses enter.
func findFor(h host, q string) host {
	h = drive.Press(h, ":")
	h = drive.Send(h, tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}) // clear the seed
	return drive.Press(h, append(strings.Split(q, ""), "enter")...)
}

// where is the find's place on the path line: "1/2", "no matches", or ""
// when there is no find.
func where(h host) string {
	_, after, ok := strings.Cut(bar(h), `": `)
	if !ok {
		return ""
	}
	return after
}

// TestFindPaintsMatches checks enter finds every match, painting the current
// one apart from the rest, and n/N move the current match around.
func TestFindPaintsMatches(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/main.go")
	if h = drive.Press(h, ":", "m", "a", "i", "n"); !h.m.Finding() || strings.Contains(raw(h), styles.FindHit.Render("main")) {
		t.Fatalf("matches painted before enter:\n%q", raw(h))
	}
	if b := bar(h); !strings.Contains(b, " find  main") {
		t.Errorf("path line while typing = %q, want the input", b)
	}
	if hints := h.m.Hints(); len(hints) != 2 || hints[0].Desc != "find" || hints[1].Desc != "cancel" {
		t.Errorf("hints while typing = %+v", hints)
	}

	h = drive.Press(h, "enter")
	current, other := styles.FindCurrent.Render("main"), styles.FindHit.Render("main")
	if h.m.Finding() || !strings.Contains(raw(h), current) || !strings.Contains(raw(h), other) {
		t.Errorf("view lacks the painted matches:\n%q", raw(h))
	}
	if b := bar(h); !strings.HasSuffix(b, ` find  "main": 1/2`) {
		t.Errorf("path line = %q, want 1/2", b)
	}
	if lineWith(h, "5 │ func main") == "" || !hasHint(h, "n/N", "next/prev") || !hasHint(h, "esc/q", "clear find") {
		t.Errorf("lines lost their numbers, or hints %+v", h.m.Hints())
	}

	for _, c := range []struct{ key, want string }{{"n", "2/2"}, {"n", "1/2"}, {"N", "2/2"}, {"N", "1/2"}} {
		if h = drive.Press(h, c.key); where(h) != c.want {
			t.Errorf("%s: %q, want %q", c.key, where(h), c.want)
		}
	}
	// The current match is painted on the line it moved to, and the one it
	// left as any other match.
	h = drive.Press(h, "n")
	rows := strings.Split(h.m.View(), "\n")
	if !strings.Contains(rows[4], current) || !strings.Contains(rows[0], other) {
		t.Errorf("rows 1 and 5 = %q, %q; want the current match on 5", rows[0], rows[4])
	}
}

// TestFindSmartCase checks a lower-case query ignores case and one with an
// upper-case letter does not.
func TestFindSmartCase(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/main.go")
	for _, c := range []struct{ q, want string }{
		{"println", "1/1"}, {"Println", "1/1"}, {"PrintLN", "no matches"}, {"MAIN", "no matches"}, {"fmt", "1/2"},
	} {
		if h = findFor(h, c.q); where(h) != c.want {
			t.Errorf("%q: %q, want %q", c.q, where(h), c.want)
		}
	}
}

// TestFindLimit checks a query matching too often keeps the first matches
// and says there are more.
func TestFindLimit(t *testing.T) {
	if h := findFor(openText(t, strings.Repeat("x", 10010)+"\n"), "x"); where(h) != "1/10000+" {
		t.Errorf("%q, want the first 10000 and more", where(h))
	}
}

// TestFindEsc checks esc while typing keeps the previous find, esc after it
// clears the find, and a second esc asks to close the file; an empty query
// clears the find too.
func TestFindEsc(t *testing.T) {
	h := findFor(open(t, git_util.FileKinds, "src/main.go"), "main")
	if h = drive.Press(h, ":", "x"); !strings.Contains(bar(h), "find  mainx") {
		t.Errorf("path line %q, want the input seeded with the query", bar(h))
	}
	if h = drive.Press(h, "esc"); where(h) != "1/2" || h.m.Finding() {
		t.Fatalf("esc while typing: %q; want the previous find kept", bar(h))
	}
	if h = drive.Press(h, "esc"); where(h) != "" || strings.Contains(raw(h), styles.FindHit.Render("main")) || h.last() != nil {
		t.Fatalf("first esc: %q, asked %+v; want the find cleared and the file open", bar(h), h.asked)
	}
	if h = drive.Press(h, "q"); h.last() != (file.CloseMsg{Path: "src/main.go"}) {
		t.Errorf("q asked %+v, want to close", h.asked)
	}

	if h = findFor(findFor(open(t, git_util.FileKinds, "src/main.go"), "main"), ""); where(h) != "" {
		t.Errorf("an empty query left %q", bar(h))
	}
}

// TestFindInputTakesText checks keys with a meaning of their own are typed
// into the query, and a pasted newline becomes a space.
func TestFindInputTakesText(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "src/main.go"), ":", "q", "a", "d", "r", "w")
	if !strings.HasSuffix(bar(h), "find  qadrw") || h.last() != nil {
		t.Errorf("path line %q, asked %+v; want every key typed", bar(h), h.asked)
	}
	if h = drive.Send(h, tea.PasteMsg{Content: "x\ny"}); !strings.HasSuffix(bar(h), "find  qadrwx y") {
		t.Errorf("after paste: %q, want the newline as a space", bar(h))
	}
	if h = drive.Send(drive.Press(h, "esc"), tea.PasteMsg{Content: "z"}); strings.Contains(bar(h), "z") {
		t.Error("a paste reached the closed input")
	}
}

// TestFindMarkdownSource checks finding in rendered Markdown switches to the
// source, and rendering it again clears the find.
func TestFindMarkdownSource(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "docs/guide.md"), "r")
	if h = findFor(h, "*emphasis*"); where(h) != "1/1" || !strings.Contains(view(h), "3 │ Some *emphasis*") {
		t.Fatalf("%q; want the source and one match:\n%s", bar(h), view(h))
	}
	if h = drive.Press(h, "r"); where(h) != "" {
		t.Errorf("rendering kept the find: %q", bar(h))
	}
}

// TestFindNotText checks : on a file that is not text only explains.
func TestFindNotText(t *testing.T) {
	h := drive.Press(open(t, git_util.FileKinds, "image.bin"), ":")
	if h.m.Finding() || h.notice != "Nothing to find in a binary file." || !strings.HasSuffix(bar(h), "  Nothing to find in a binary file.") {
		t.Errorf("finding %v, path line %q; want a note", h.m.Finding(), bar(h))
	}
}

// TestFindScrollsToMatch checks the current match is scrolled into view:
// down to a far line, and sideways to a match past the right edge.
func TestFindScrollsToMatch(t *testing.T) {
	var b strings.Builder
	for i := range 200 {
		if i == 150 {
			b.WriteString("the needle\n")
			continue
		}
		b.WriteString("hay\n")
	}
	b.WriteString(strings.Repeat("x", 300) + "pin\n")
	h := findFor(openText(t, b.String()), "needle")
	if !strings.Contains(view(h), "151 │ the needle") {
		t.Fatalf("needle not in view:\n%s", view(h))
	}
	// pin is past the right edge: only panning shows it.
	if h = findFor(h, "pin"); !strings.Contains(view(h), "xpin") {
		t.Errorf("pin not in view:\n%s", view(h))
	}
	// Back to a match near the left edge, the view pans back.
	if h = findFor(h, "needle"); lineWith(h, "151 │ the needle") == "" {
		t.Errorf("the view did not pan back:\n%s", view(h))
	}
}

// TestFindScrollsWrapped checks a match on a continuation row of a wrapped
// line is scrolled into view, and that the first match is the first at or
// below the top of the view.
func TestFindScrollsWrapped(t *testing.T) {
	s := "start\n" + "pin" + strings.Repeat("y", 4000) + "pin\nend pin\n"
	h := findFor(drive.Press(openText(t, s), "w"), "pin")
	if where(h) != "1/3" || top(h) != "1 │ start" {
		t.Fatalf("%q, top %q; want the first match, unscrolled", where(h), top(h))
	}
	// The second match is on the 43rd row the long line wraps to.
	if h = drive.Press(h, "n"); !strings.Contains(view(h), "ypin") {
		t.Errorf("match at the end of the wrapped line not in view:\n%s", view(h))
	}
	if h = drive.Press(h, "n"); !strings.Contains(view(h), "end pin") {
		t.Errorf("third match not in view:\n%s", view(h))
	}
	// From the bottom, the first match on screen is the long line's last.
	if h = findFor(drive.Press(h, "esc", "G"), "pin"); where(h) != "2/3" {
		t.Errorf("from the bottom: %q, want 2/3", where(h))
	}
}

// TestFindPanReachesLineEnd checks the widest line can still be scrolled to
// its end (see pane.SidePad) with matches painted on it.
func TestFindPanReachesLineEnd(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/long.txt")
	// With a match elsewhere, and with the current match the line's last.
	if h = panRight(findFor(h, "short")); !panAtEnd(h) {
		t.Errorf("panned with a find: %q, want the line's last digits", lineWith(h, "2 │"))
	}
	if h = drive.Press(findFor(h, "56789"), "N"); where(h) != "30/30" || !panAtEnd(h) {
		t.Errorf("last match (%s): %q, want the line's end in view", where(h), lineWith(h, "2 │"))
	}
}

// TestFindFollowsRevision checks a find kept across revisions is run again
// on the new content, and is the file's: another file drops it.
func TestFindFollowsRevision(t *testing.T) {
	r, commits := repo(t, moveFixture)
	h := findFor(newHost(t, r).show("kept.txt", commits[0].Hash), "e")
	if where(h) != "1/1" {
		t.Fatalf("second commit: %q, want 1/1", where(h))
	}
	if h = h.at(commits[1].Hash); where(h) != "1/100" {
		t.Errorf("first commit: %q, want 1/100", where(h))
	}
	if h = h.show("other.txt", commits[1].Hash); where(h) != "" {
		t.Errorf("the next file has the find: %q", bar(h))
	}
}

// TestPathLineFits checks the path line gives way on a narrow screen: the
// file's summary goes first, then the path's leading directories, while the
// find, typed or found, stays whole.
func TestPathLineFits(t *testing.T) {
	const p = "a/very/deeply/nested/directory/tree/holding/the/file.txt"
	h := open(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write(p, "some text\n").Commit("deep")
	}, p)
	h.m = h.m.SetSize(60, 30)
	if got := bar(h); got != "/"+p {
		t.Errorf("no room for the summary: %q, want the whole path alone", got)
	}

	h = findFor(h, "some text with a query far longer than the line has room for")
	got := strings.Split(ansi.Strip(h.m.Bar("")), "\n")[0]
	if !strings.HasPrefix(got, "…") || !strings.Contains(got, "/file.txt   find  ") || !strings.HasSuffix(got, `…": no matches`) {
		t.Errorf("found: %q, want the path cut at its start and the query cut", got)
	}
	if w := ansi.StringWidth(got); w != 60 {
		t.Errorf("found: %d columns, want the line filled to 60", w)
	}

	if got := bar(drive.Press(h, ":")); !strings.Contains(got, "file.txt   find  ") || ansi.StringWidth(got) > 60 {
		t.Errorf("typing: %q, want the input after the path's end", got)
	}

	h.m = h.m.SetSize(200, 30)
	if got := bar(h); !strings.HasPrefix(got, "/"+p+"  1 line · 10 B   find  ") {
		t.Errorf("wide: %q, want everything", got)
	}
}

// TestFindInputFits checks the input shrinks with the screen, but not below
// its minimum, nor grows past its maximum.
func TestFindInputFits(t *testing.T) {
	long := strings.Repeat("q", 60)
	for _, c := range []struct{ width, shown int }{{20, 8}, {200, 32}} {
		h := open(t, git_util.FileKinds, "crlf.txt")
		h.m = h.m.SetSize(c.width, 30)
		h = drive.Press(h, append([]string{":"}, strings.Split(long, "")...)...)
		_, input, _ := strings.Cut(strings.Split(ansi.Strip(h.m.Bar("")), "\n")[0], "find  ")
		if n := strings.Count(input, "q"); n != c.shown-1 && n != c.shown {
			t.Errorf("at %d columns the input shows %d of the query (%q), want about %d", c.width, n, input, c.shown)
		}
	}
}

// TestFindPaintsWrapped checks moving the current match repaints it where
// lines wrap too: on the rows the viewport shows, not the lines they are
// cut from.
func TestFindPaintsWrapped(t *testing.T) {
	s := "pin one\npin two\n" + strings.Repeat("x", 300) + "\n"
	h := findFor(drive.Press(openText(t, s), "w"), "pin")
	current, other := styles.FindCurrent.Render("pin"), styles.FindHit.Render("pin")
	rows := strings.Split(h.m.View(), "\n")
	if !strings.Contains(rows[0], current) || !strings.Contains(rows[1], other) {
		t.Fatalf("rows 1 and 2 = %q, %q; want the current match on 1", rows[0], rows[1])
	}
	h = drive.Press(h, "n")
	rows = strings.Split(h.m.View(), "\n")
	if !strings.Contains(rows[1], current) || !strings.Contains(rows[0], other) {
		t.Errorf("after n, rows 1 and 2 = %q, %q; want the current match on 2", rows[0], rows[1])
	}
}
