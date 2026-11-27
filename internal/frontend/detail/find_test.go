// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// findFor opens the find input, replaces the query it is seeded with by q
// and presses enter.
func findFor(m Model, q string) Model {
	m = drive.Press(m, ":")
	m, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}) // clear the seed
	keys := []string{}
	for _, r := range q {
		keys = append(keys, string(r))
	}
	return drive.Press(m, append(keys, "enter")...)
}

// openText opens a one-file repository holding text at f.txt.
func openText(t *testing.T, text string) Model {
	t.Helper()
	build := func(fs billy.Filesystem) error {
		return git_util.NewBareRepo(fs, "repo").Write("f.txt", text).Commit("text").Err()
	}
	return openPath(t, newModel(t, build, metadata.Repo{Name: "text", Path: "repo"}), "f.txt")
}

// TestFindPaintsMatches checks enter finds every match, painting the current
// one apart from the rest, and n/N move the current match around.
func TestFindPaintsMatches(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	if m = drive.Press(m, ":", "m", "a", "i", "n"); len(m.file.findHits) != 0 || !m.file.finding {
		t.Fatalf("matches found before enter: %+v", m.file.findHits)
	}
	if bar := lineWith(m, "/src/main.go"); !strings.Contains(bar, " find  main") {
		t.Errorf("path line while typing = %q, want the input", bar)
	}

	m = drive.Press(m, "enter")
	current, other := m.styles.findCurrent.Render("main"), m.styles.findHit.Render("main")
	view := m.View()
	if m.file.finding || len(m.file.findHits) != 2 {
		t.Fatalf("after enter: typing %v, hits %+v; want two matches", m.file.finding, m.file.findHits)
	}
	if !strings.Contains(view, current) || !strings.Contains(view, other) {
		t.Errorf("view lacks the painted matches:\n%q", view)
	}
	if bar := lineWith(m, "/src/main.go"); !strings.Contains(bar, ` find  "main": 1/2`) {
		t.Errorf("path line = %q, want 1/2", bar)
	}
	if !strings.Contains(lineWith(m, "func main"), "5 │") {
		t.Error("lines lost their numbers")
	}

	for _, c := range []struct {
		key  string
		want int
	}{{"n", 1}, {"n", 0}, {"N", 1}, {"N", 0}} {
		if m = drive.Press(m, c.key); m.file.findCur != c.want {
			t.Errorf("%s: current = %d, want %d", c.key, m.file.findCur, c.want)
		}
	}
	// The current match is painted on the line it moved to, and the one it
	// left as any other match.
	m = drive.Press(m, "n")
	rows := strings.Split(m.fileVP.View(), "\n")
	if !strings.Contains(rows[4], current) || !strings.Contains(rows[0], other) {
		t.Errorf("rows 1 and 5 = %q, %q; want the current match on 5", rows[0], rows[4])
	}
}

// TestFindSmartCase checks a lower-case query ignores case and one with an
// upper-case letter does not.
func TestFindSmartCase(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	for _, c := range []struct {
		q    string
		hits int
	}{{"println", 1}, {"Println", 1}, {"PrintLN", 0}, {"MAIN", 0}, {"fmt", 2}} {
		if m = findFor(m, c.q); len(m.file.findHits) != c.hits {
			t.Errorf("%q: %d matches, want %d", c.q, len(m.file.findHits), c.hits)
		}
	}
	if m = findFor(m, "nope"); !strings.Contains(lineWith(m, "/src/main.go"), ` find  "nope": no matches`) {
		t.Errorf("path line = %q, want no matches", lineWith(m, "/src/main.go"))
	}
}

func TestFindHits(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		q     string
		want  []findHit
	}{
		{"no overlap", []string{"aaaa"}, "aa", []findHit{{0, 0, 2}, {0, 2, 4}}},
		{"each line", []string{"ab", "", "xab"}, "ab", []findHit{{0, 0, 2}, {2, 1, 3}}},
		{"cells, not bytes", []string{"한글 main"}, "main", []findHit{{0, 5, 9}}},
		{"unicode case", []string{"xÄBc"}, "äb", []findHit{{0, 1, 3}}},
		{"ascii case", []string{"Foo FOO foo"}, "foo", []findHit{{0, 0, 3}, {0, 4, 7}, {0, 8, 11}}},
		{"case kept", []string{"Foo FOO foo"}, "FOO", []findHit{{0, 4, 7}}},
	} {
		got, more := findHits(c.lines, c.q)
		if more || len(got) != len(c.want) {
			t.Errorf("%s: %+v (more %v), want %+v", c.name, got, more, c.want)
			continue
		}
		for i := range got {
			if got[i] != c.want[i] {
				t.Errorf("%s: hit %d = %+v, want %+v", c.name, i, got[i], c.want[i])
			}
		}
	}

	hits, more := findHits([]string{strings.Repeat("x", findLimit+5)}, "x")
	if len(hits) != findLimit || !more {
		t.Errorf("%d matches, more %v; want the first %d and more", len(hits), more, findLimit)
	}
}

// TestFindEsc checks esc while typing keeps the previous find, esc after it
// clears the find, and a second esc closes the file.
func TestFindEsc(t *testing.T) {
	m := findFor(openPath(t, newFileKindsModel(t), "src/main.go"), "main")
	if m = drive.Press(m, ":", "x"); m.findInput.Value() != "mainx" {
		t.Errorf("input = %q, want it seeded with the query", m.findInput.Value())
	}
	if m = drive.Press(m, "esc"); m.file.findQuery != "main" || len(m.file.findHits) != 2 {
		t.Fatalf("esc while typing: query %q hits %d; want the previous find kept", m.file.findQuery, len(m.file.findHits))
	}
	if !strings.Contains(lineWith(m, "esc"), "esc/q clear find") {
		t.Errorf("hints = %q, want esc/q clear find", lineWith(m, "esc"))
	}
	if m = drive.Press(m, "esc"); m.file.path == "" || m.file.findQuery != "" || strings.Contains(m.View(), m.styles.findHit.Render("main")) {
		t.Fatalf("first esc: open %q, query %q; want the find cleared and the file open", m.file.path, m.file.findQuery)
	}
	if m = drive.Press(m, "esc"); m.file.path != "" {
		t.Error("second esc left the file open")
	}

	// An empty query clears the find too.
	m = findFor(findFor(openPath(t, newFileKindsModel(t), "src/main.go"), "main"), "")
	if m.file.findQuery != "" {
		t.Errorf("empty query left %q", m.file.findQuery)
	}
}

// TestFindInputTakesText checks keys with a meaning of their own are typed
// into the query, and a pasted newline becomes a space.
func TestFindInputTakesText(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "src/main.go"), ":", "?", "q", "b", "a")
	if m.helpOpen || m.closed || m.picker.IsOpen() || m.file.blame || m.findInput.Value() != "?qba" {
		t.Errorf("input %q (help %v, closed %v, picker %v, blame %v); want every key typed", m.findInput.Value(), m.helpOpen, m.closed, m.picker.IsOpen(), m.file.blame)
	}
	m, _ = m.Update(tea.PasteMsg{Content: "x\ny"})
	if got := m.findInput.Value(); got != "?qbax y" {
		t.Errorf("after paste: %q, want the newline as a space", got)
	}
}

// TestFindAndBlameExclusive checks find is not offered while blame is on,
// and turning blame on clears the find.
func TestFindAndBlameExclusive(t *testing.T) {
	m := drive.Press(openPath(t, newMultiAuthorModel(t), "poem.txt"), "a", ":")
	if m.file.finding || !m.blameShown() || !strings.Contains(lineWith(m, "/poem.txt"), "Turn blame off (a) first.") {
		t.Fatalf("':' with blame on: finding %v, blame %v, path line %q; want a note only", m.file.finding, m.blameShown(), lineWith(m, "/poem.txt"))
	}
	if footer := lineWith(m, "esc/q close"); strings.Contains(footer, ": find") {
		t.Errorf("hints with blame on = %q, want no find", footer)
	}
	if m = findFor(drive.Press(m, "a"), "line"); len(m.file.findHits) != 4 {
		t.Fatalf("find with blame off: %d hits, want 4", len(m.file.findHits))
	}
	if m = drive.Press(m, "a"); !m.blameShown() || m.file.findQuery != "" || len(m.file.findHits) != 0 {
		t.Errorf("a with a find: blame %v, query %q; want blame on and the find cleared", m.blameShown(), m.file.findQuery)
	}
}

// TestFindMarkdownSource checks finding in rendered Markdown switches to the
// source, and rendering it again clears the find.
func TestFindMarkdownSource(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "docs/guide.md"), "r")
	if m = findFor(m, "*emphasis*"); m.file.rendered || len(m.file.findHits) != 1 {
		t.Fatalf("rendered %v, hits %d; want the source and one match", m.file.rendered, len(m.file.findHits))
	}
	if m = drive.Press(m, "r"); m.file.findQuery != "" {
		t.Errorf("rendering kept the find %q", m.file.findQuery)
	}
}

// TestFindNotText checks : on a file that is not text only explains.
func TestFindNotText(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "image.bin"), ":")
	if m.file.finding || !strings.Contains(lineWith(m, "/image.bin"), "Nothing to find in a binary file.") {
		t.Errorf("typing %v, path line %q; want a note", m.file.finding, lineWith(m, "/image.bin"))
	}
	if footer := lineWith(m, "esc/q close"); strings.Contains(footer, "find") {
		t.Errorf("binary hints = %q, want no find", footer)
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
	m := findFor(openText(t, b.String()), "needle")
	if !strings.Contains(plainView(m), "151 │ the needle") {
		t.Fatalf("needle not in view (y %d):\n%s", m.fileVP.YOffset(), plainView(m))
	}

	m = findFor(m, "pin")
	if m.fileVP.XOffset() == 0 || !strings.Contains(plainView(m), "xpin") {
		t.Errorf("pin not in view (x %d):\n%s", m.fileVP.XOffset(), plainView(m))
	}
	// Back to a match near the left edge, the view pans back.
	if m = findFor(m, "needle"); m.fileVP.XOffset() != 0 {
		t.Errorf("x offset %d at a match on the left", m.fileVP.XOffset())
	}
}

// TestFindScrollsWrapped checks a match on a continuation row of a wrapped
// line is scrolled into view, and that the first match is the first at or
// below the top of the view.
func TestFindScrollsWrapped(t *testing.T) {
	text := "start\n" + "pin" + strings.Repeat("y", 4000) + "pin\nend pin\n"
	m := findFor(drive.Press(openText(t, text), "w"), "pin")
	if m.file.findCur != 0 || m.fileVP.YOffset() != 0 {
		t.Fatalf("current %d, y %d; want the first match, unscrolled", m.file.findCur, m.fileVP.YOffset())
	}
	// The second match is on the 43rd row the long line wraps to.
	if m = drive.Press(m, "n"); !strings.Contains(plainView(m), "ypin") {
		t.Errorf("match at the end of the wrapped line not in view (y %d):\n%s", m.fileVP.YOffset(), plainView(m))
	}
	if m = drive.Press(m, "n"); !strings.Contains(plainView(m), "end pin") {
		t.Errorf("third match not in view:\n%s", plainView(m))
	}

	// From the bottom, the first match on screen is the long line's last.
	m = findFor(drive.Press(m, "esc", "G"), "pin")
	if m.file.findCur != 1 {
		t.Errorf("from the bottom: current %d, want 1", m.file.findCur)
	}
}

// TestFindPanReachesLineEnd checks the widest line can still be scrolled to
// its end (see sidePad) with matches painted on it.
func TestFindPanReachesLineEnd(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/long.txt")
	// With a match elsewhere, and with the current match the line's last.
	if m = panRight(findFor(m, "short")); !panAtEnd(m) {
		t.Errorf("panned with a find: %q, want the line's last digits", lineWith(m, "2 │"))
	}
	if m = drive.Press(findFor(m, "56789"), "N"); m.file.findCur != len(m.file.findHits)-1 || !panAtEnd(m) {
		t.Errorf("last match (%d of %d): %q, want the line's end in view", m.file.findCur, len(m.file.findHits), lineWith(m, "2 │"))
	}
}

// TestFindFollowsRevision checks a find kept across a ref change is run again
// on the new revision's content.
func TestFindFollowsRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = findFor(openPath(t, m, "kept.txt"), "e")
	if len(m.file.findHits) != 1 {
		t.Fatalf("HEAD: %d matches, want 1", len(m.file.findHits))
	}
	if m = jumpToTag(t, m); m.file.findQuery != "e" || len(m.file.findHits) != 100 {
		t.Errorf("at the tag: query %q, %d matches; want e and 100", m.file.findQuery, len(m.file.findHits))
	}
}

// TestFindClearedByOtherFile checks the find belongs to the file it was made
// in.
func TestFindClearedByOtherFile(t *testing.T) {
	m := findFor(openPath(t, newFileKindsModel(t), "src/main.go"), "main")
	m = drive.Press(cursorOn(t, drive.Press(m, "esc", "esc"), "src/long.txt"), "enter")
	if m.file.path != "src/long.txt" || m.file.findQuery != "" || len(m.file.findHits) != 0 {
		t.Errorf("next file has the find %q", m.file.findQuery)
	}
}

// TestPaintASCIIMatchesStyleRanges checks the fast painter gives every cell
// the content and style lipgloss.StyleRanges does, on highlighted source with
// bold, italic and colored tokens, matches inside and across tokens, at the
// start and end of lines.
func TestPaintASCIIMatchesStyleRanges(t *testing.T) {
	src := []string{
		"package main",
		"",
		"// Comment about main, in italics.",
		"func main() { return fmt.Sprintf(\"%d main\", 42) }",
		"type T struct{ x, y int } // main",
		"main",
		"    ",
	}
	for _, dark := range []bool{true, false} {
		colored, err := highlight.Highlight(context.Background(), highlight.Detect("x.go", strings.Join(src, "\n")), src, dark)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{"main", "n", "in", " ", "c", "t s", "() {", "42) }", "x, y"} {
			m := Model{styles: defaultStyles()}
			m.file.lines = src
			m.file.findHits, _ = findHits(src, q)
			for cur := range m.file.findHits {
				m.file.findCur = cur
				for l, base := range colored {
					first, last := lineHits(&m, l)
					fast, ok := m.paintASCII(base, first, last)
					if !ok {
						t.Fatalf("paintASCII gave up on %q", base)
					}
					slow := m.paintSlow(base, l)
					if a, b := cells(fast), cells(slow); !slices.Equal(a, b) {
						t.Errorf("dark %v, %q, current %d, line %d:\nfast %q\nslow %q", dark, q, cur, l, fast, slow)
					}
				}
			}
		}
	}
	// Anything but a style sequence makes it give up.
	m := Model{styles: defaultStyles()}
	m.file.lines = []string{"ab"}
	m.file.findHits, _ = findHits(m.file.lines, "a")
	if _, ok := m.paintASCII("\x1b]8;;x\x1b\\ab", 0, 1); ok {
		t.Error("paintASCII took a hyperlink")
	}
}

// lineHits is the range of findHits on line l.
func lineHits(m *Model, l int) (int, int) {
	hits := m.file.findHits
	first := 0
	for first < len(hits) && hits[first].line < l {
		first++
	}
	last := first
	for last < len(hits) && hits[last].line == l {
		last++
	}
	return first, last
}

// paintSlow paints line l the general way, with lipgloss.StyleRanges.
func (m *Model) paintSlow(base string, l int) string {
	first, last := lineHits(m, l)
	if first == last {
		return base
	}
	var ranges []lipgloss.Range
	for i := first; i < last; i++ {
		style := m.styles.findHit
		if i == m.file.findCur {
			style = m.styles.findCurrent
		}
		ranges = append(ranges, lipgloss.NewRange(m.file.findHits[i].col, m.file.findHits[i].end, style))
	}
	return lipgloss.StyleRanges(base, ranges...)
}

// cell is what a terminal shows in one cell.
type cell struct {
	content string
	style   uv.Style
}

// cells is s as a terminal draws it, cell by cell.
func cells(s string) []cell {
	var out []cell
	for _, line := range uv.NewStyledString(s).Lines(ansi.GraphemeWidth) {
		for _, c := range line {
			out = append(out, cell{c.Content, c.Style})
		}
	}
	return out
}

// TestPathLineFits checks the path line gives way on a narrow screen: the
// file's summary goes first, then the path's leading directories, while the
// find, typed or found, stays whole.
func TestPathLineFits(t *testing.T) {
	const p = "a/very/deeply/nested/directory/tree/holding/the/file.txt"
	build := func(fs billy.Filesystem) error {
		return git_util.NewBareRepo(fs, "repo").Write(p, "some text\n").Commit("deep").Err()
	}
	m := openPath(t, newModel(t, build, metadata.Repo{Name: "deep", Path: "repo"}), p)
	m, _ = m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	bar := func(m Model) string { return strings.TrimRight(strings.Split(plainView(m), "\n")[4], " ") }

	if got := bar(m); got != "/"+p {
		t.Errorf("no room for the summary: %q, want the whole path alone", got)
	}

	m = findFor(m, "some text with a query far longer than the line has room for")
	got := bar(m)
	if !strings.HasPrefix(got, "…") || !strings.Contains(got, "/file.txt   find  ") || !strings.HasSuffix(got, `…": no matches`) {
		t.Errorf("found: %q, want the path cut at its start and the query cut", got)
	}
	if w := ansi.StringWidth(got); w != 60 {
		t.Errorf("found: %d columns, want the line filled to 60", w)
	}

	m = drive.Press(m, ":")
	if got := bar(m); !strings.Contains(got, "file.txt   find  ") || ansi.StringWidth(got) > 60 {
		t.Errorf("typing: %q, want the input after the path's end", got)
	}

	// The input shrinks with the screen, but not below its minimum.
	m, _ = m.Update(tea.WindowSizeMsg{Width: 20, Height: 30})
	if got := m.findInput.Width(); got != findInputMinWidth {
		t.Errorf("input width at 20 columns = %d, want %d", got, findInputMinWidth)
	}
	m, _ = m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	if got := m.findInput.Width(); got != findInputWidth {
		t.Errorf("input width at 200 columns = %d, want %d", got, findInputWidth)
	}
	if got := bar(drive.Press(m, "esc")); !strings.HasPrefix(got, "/"+p+"  1 line · 10 B   find  ") {
		t.Errorf("wide: %q, want everything", got)
	}
}

func TestTruncateLeft(t *testing.T) {
	for _, c := range []struct {
		s     string
		width int
		want  string
	}{
		{"/a/b.go", 7, "/a/b.go"},
		{"/a/b.go", 6, "…/b.go"},
		{"/한글/b.go", 7, "…/b.go"},
		{"/a/b.go", 0, ""},
		{"/a/b.go", 1, "…"},
	} {
		if got := truncateLeft(c.s, c.width); got != c.want {
			t.Errorf("truncateLeft(%q, %d) = %q, want %q", c.s, c.width, got, c.want)
		}
	}
}

// TestQClosesFile checks q goes back a step in the file view like esc: it
// clears a find first, then closes the file, and only then leaves the
// screen.
func TestQClosesFile(t *testing.T) {
	for name, m := range map[string]Model{
		"plain":     openPath(t, newFileKindsModel(t), "src/main.go"),
		"with find": findFor(openPath(t, newFileKindsModel(t), "src/main.go"), "main"),
	} {
		if lineWith(m, "• esc/q ") == "" {
			t.Errorf("%s: hints %q lack esc/q", name, lineWith(m, "• esc"))
		}
		if leaves(m, "q") {
			t.Errorf("%s: q left the screen", name)
		}
		if m.file.findQuery != "" {
			if m = drive.Press(m, "q"); m.file.findQuery != "" || m.file.path == "" {
				t.Errorf("%s: q left query %q, file %q; want the find cleared", name, m.file.findQuery, m.file.path)
			}
		}
		if m = drive.Press(m, "q"); m.file.path != "" || m.tab != tabCode || m.closed {
			t.Errorf("%s: q left file %q, tab %v, closed %v; want the Code tab", name, m.file.path, m.tab, m.closed)
		}
		if !leaves(m, "q") {
			t.Errorf("%s: second q did not leave the screen", name)
		}
	}
}
