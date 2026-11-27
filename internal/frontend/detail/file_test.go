// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"image/color"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func newFileKindsModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.FileKinds), metadata.Repo{Name: "file-kinds", Path: "repo"})
}

// openPath walks the Code tab to the file at p and opens it.
func openPath(t *testing.T, m Model, p string) Model {
	t.Helper()
	m = enterPath(t, m, p)
	if m.file.path != p || !m.fileLoaded() {
		t.Fatalf("file view not open on %s (open: %q, loaded: %v)", p, m.file.path, m.fileLoaded())
	}
	return m
}

// TestFileViewOpens opens a file from the Code tab and checks that the path
// line replaces the tab bar and the text is shown with line numbers and tabs
// expanded.
func TestFileViewOpens(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")

	bar := lineWith(m, "/src/main.go")
	if !strings.Contains(bar, "7 lines") || !strings.Contains(bar, "63 B") {
		t.Errorf("path line = %q, want the line count and size", bar)
	}
	plain := plainView(m)
	for _, tab := range []string{"README", "History"} {
		if strings.Contains(plain, tab) {
			t.Errorf("file view still shows the %s tab:\n%s", tab, plain)
		}
	}
	if l := lineWith(m, "package main"); !strings.HasPrefix(l, "1 │ ") {
		t.Errorf("first line = %q, want it numbered", l)
	}
	// Tabs are expanded up front, not left to the terminal, so line widths
	// (and how far a line scrolls sideways) are right.
	if got := m.file.lines[5]; got != `    fmt.Println("hi")` {
		t.Errorf("indented line = %q, want the tab expanded to 4 spaces", got)
	}
}

// TestFileViewOpenKeys checks every key that opens a directory also opens a
// file.
func TestFileViewOpenKeys(t *testing.T) {
	m := cursorOn(t, switchTo(newFileKindsModel(t), tabCode), "crlf.txt")
	for _, key := range []string{"enter", "space", "l", "right"} {
		if got := drive.Press(m, key); got.file.path != "crlf.txt" {
			t.Errorf("%s opened %q, want crlf.txt", key, got.file.path)
		}
	}
}

// TestFileViewEscCloses checks esc returns to the Code tab with the cursor on
// the file, rather than going back a revision.
func TestFileViewEscCloses(t *testing.T) {
	m := newFileKindsModel(t)
	m.back = []revState{{ref: m.ref, rev: m.rev}} // something esc could go back to
	m = openPath(t, m, "src/main.go")
	m.codeCursor = 0 // src/long.txt; closing must still land on main.go

	m = drive.Press(m, "esc")
	if m.file.path != "" || m.tab != tabCode || m.codePath != "src" || len(m.back) != 1 {
		t.Fatalf("after esc: file %q tab %d dir %q back %d; want Code in src, the stack untouched",
			m.file.path, m.tab, m.codePath, len(m.back))
	}
	if e, ok := m.currentEntry(); !ok || e.Path != "src/main.go" {
		t.Errorf("cursor on %q, want src/main.go", e.Path)
	}
	if !strings.Contains(plainView(m), "History") {
		t.Error("the tab bar did not come back")
	}
}

// TestFileViewTabKeysIgnored checks the tab keys do not switch tabs behind
// the file view.
func TestFileViewTabKeysIgnored(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "crlf.txt")
	if m = drive.Press(m, "tab", "shift+tab", "tab"); m.tab != tabCode || m.file.path != "crlf.txt" {
		t.Errorf("tab keys: tab %d file %q; want the file still open over Code", m.tab, m.file.path)
	}
}

// TestFileViewCRLF checks CRLF line endings are shown as plain lines.
func TestFileViewCRLF(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "crlf.txt")
	if len(m.file.lines) != 2 || m.file.lines[0] != "first" || m.file.lines[1] != "second" {
		t.Errorf("lines = %q, want [first second]", m.file.lines)
	}
}

// TestFileViewNonText checks the notes shown for files that are not text.
func TestFileViewNonText(t *testing.T) {
	for path, want := range map[string]string{
		"empty.txt":  "(empty file)",
		"image.bin":  "Binary file not shown.",
		"big.log":    "File too large to display",
		"link":       "Symbolic link to src/main.go",
		"vendor/lib": "Submodule at commit " + git_util.FileKindsSubmoduleCommit,
	} {
		m := openPath(t, newFileKindsModel(t), path)
		if !strings.Contains(plainView(m), want) {
			t.Errorf("%s: view lacks %q:\n%s", path, want, plainView(m))
		}
	}
}

// TestFileViewScrolls checks vertical scrolling in a file longer than the
// screen.
func TestFileViewScrolls(t *testing.T) {
	m := newModel(t, builder(git_util.LongReadme), metadata.Repo{Name: "long", Path: "repo"})
	m = openPath(t, m, "README.md")

	if m = drive.Press(m, "j", "j"); m.fileVP.YOffset() != 2 {
		t.Errorf("after j j: YOffset %d, want 2", m.fileVP.YOffset())
	}
	if m = drive.Press(m, "k"); m.fileVP.YOffset() != 1 {
		t.Errorf("after k: YOffset %d, want 1", m.fileVP.YOffset())
	}
	m = drive.Press(m, "G")
	if last := len(m.file.lines); !strings.Contains(plainView(m), strconv.Itoa(last)+" │ lantern is released") {
		t.Errorf("after G the last line (%d) is not shown:\n%s", last, plainView(m))
	}
	if m = drive.Press(m, "g"); m.fileVP.YOffset() != 0 {
		t.Errorf("after g: YOffset %d, want 0", m.fileVP.YOffset())
	}
}

// TestFileViewPansAndWraps checks a long line scrolls sideways, and wraps
// instead with w.
func TestFileViewPansAndWraps(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/long.txt")
	before := lineWith(m, "0123456789")

	m = drive.Press(m, "l", "l")
	if m.fileVP.XOffset() != 2*fileHorizontalStep {
		t.Errorf("after l l: XOffset %d, want %d", m.fileVP.XOffset(), 2*fileHorizontalStep)
	}
	if after := lineWith(m, "6789"); after == before || !strings.HasPrefix(after, "2 │ 2345") {
		t.Errorf("after l l the long line reads %q, want it to start 12 columns in", after)
	}
	if m = drive.Press(m, "h"); m.fileVP.XOffset() != fileHorizontalStep {
		t.Errorf("after h: XOffset %d, want %d", m.fileVP.XOffset(), fileHorizontalStep)
	}

	m = drive.Press(m, "w")
	if !m.fileVP.SoftWrap || m.fileVP.XOffset() != 0 {
		t.Fatalf("w: SoftWrap %v XOffset %d; want wrapped from the left edge", m.fileVP.SoftWrap, m.fileVP.XOffset())
	}
	// The 300-column line wraps under a blank gutter, before "end" on line 3.
	lines := strings.Split(plainView(m), "\n")
	var cont, end bool
	for _, l := range lines {
		cont = cont || strings.HasPrefix(l, "  │ ")
		end = end || strings.HasPrefix(l, "3 │ end")
	}
	if !cont || !end {
		t.Errorf("wrapped view lacks a continuation line or line 3:\n%s", plainView(m))
	}
	if m = drive.Press(m, "w"); m.fileVP.SoftWrap {
		t.Error("a second w did not unwrap")
	}
}

// TestFileViewRendersMarkdown checks r switches a Markdown file between its
// source and its rendering, and does nothing for other files.
func TestFileViewRendersMarkdown(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "docs/guide.md")
	if !strings.Contains(plainView(m), "*emphasis*") {
		t.Fatalf("source view lacks the raw Markdown:\n%s", plainView(m))
	}
	m = drive.Press(m, "r")
	plain := plainView(m)
	if strings.Contains(plain, "*emphasis*") || !strings.Contains(plain, "emphasis") || strings.Contains(plain, "1 │") {
		t.Errorf("rendered view still shows source or line numbers:\n%s", plain)
	}
	if m = drive.Press(m, "r"); !strings.Contains(plainView(m), "*emphasis*") {
		t.Error("a second r did not return to the source")
	}

	m = openPath(t, drive.Press(m, "esc", "h"), "src/main.go")
	if m = drive.Press(m, "r"); m.file.rendered {
		t.Error("r rendered a Go file")
	}
}

// moveFixture has a file that exists on both refs (kept.txt, 100 lines on
// the tag, rewritten after it), and one only on the tag (gone/deep/old.txt,
// whose whole directory is removed later).
func moveFixture(fs billy.Filesystem) error {
	kept := "one\n" + strings.Repeat("more\n", 99)
	return git_util.NewBareRepo(fs, "repo").
		Write("kept.txt", kept).
		Write("gone/deep/old.txt", "old\n").
		Write("other.txt", "x\n").
		Commit("first").
		Tag("v1").
		Write("kept.txt", "changed\n").
		Remove("gone/deep/old.txt").
		Commit("second").
		Err()
}

// jumpToTag selects the first tag through the picker.
func jumpToTag(t *testing.T, m Model) Model {
	t.Helper()
	m = drive.Press(m, "b")
	for i, r := range m.picker.refs {
		if r.Kind == git.RefTag {
			m.picker.cursor = i
			return drive.Press(m, "enter")
		}
	}
	t.Fatal("no tag in the picker")
	return m
}

// TestFileViewFollowsRevision opens a file, switches to a revision that also
// has it, and checks it stays open with that revision's content; going back
// restores the first revision's content where it was scrolled to.
func TestFileViewFollowsRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = openPath(t, m, "kept.txt")
	if m.file.lines[0] != "changed" {
		t.Fatalf("HEAD kept.txt = %q", m.file.lines)
	}

	m = jumpToTag(t, m)
	if m.file.path != "kept.txt" || !m.fileLoaded() || m.file.lines[0] != "one" {
		t.Fatalf("at the tag: file %q loaded %v lines %q; want v1's kept.txt", m.file.path, m.fileLoaded(), m.file.lines)
	}
	if !strings.Contains(plainView(m), "v1 (tag") {
		t.Error("control row does not show the tag")
	}

	// Scroll, leave for the branch, and come back.
	m = drive.Press(m, "j", "j", "j")
	if m.fileVP.YOffset() != 3 {
		t.Fatalf("could not scroll the file: YOffset %d", m.fileVP.YOffset())
	}
	m = drive.Press(m, "b")
	m.picker.cursor = 0 // the branch
	m = drive.Press(m, "enter")
	if m.file.lines[0] != "changed" {
		t.Fatalf("back on the branch: lines %q", m.file.lines)
	}

	m = drive.Press(m, "esc") // closes the file
	m = drive.Press(m, "esc") // goes back to the tag
	if m.ref.Kind != git.RefTag || m.file.path != "kept.txt" || !m.fileLoaded() {
		t.Fatalf("after going back: ref %+v file %q loaded %v", m.ref, m.file.path, m.fileLoaded())
	}
	if m.file.lines[0] != "one" || m.fileVP.YOffset() != 3 {
		t.Errorf("restored content %q at line %d, want v1's at line 3", m.file.lines[0], m.fileVP.YOffset())
	}
}

// TestFileViewMissingAtRevision opens a file only the tag has, moves to the
// branch, and checks the view closes onto the nearest directory that exists.
func TestFileViewMissingAtRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = jumpToTag(t, m)
	m = openPath(t, m, "gone/deep/old.txt")

	m = drive.Press(m, "b")
	m.picker.cursor = 0 // the branch
	m = drive.Press(m, "enter")
	if m.ref.Kind != git.RefBranch {
		t.Fatalf("ref %+v, want the branch", m.ref)
	}
	if m.file.path != "" || m.tab != tabCode || m.codePath != "" {
		t.Errorf("file %q tab %d dir %q; want the file closed, Code at the root", m.file.path, m.tab, m.codePath)
	}
	if !strings.Contains(plainView(m), "kept.txt") {
		t.Errorf("root listing not shown:\n%s", plainView(m))
	}
	if want := "/  · gone/deep/old.txt not found at " + git.ShortHash(m.rev); !strings.Contains(plainView(m), want) {
		t.Errorf("view lacks %q:\n%s", want, plainView(m))
	}
}

// TestFileViewHints checks the hints follow what the file can do.
func TestFileViewHints(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "docs/guide.md")
	footer := lineWith(m, "esc/q close")
	for _, want := range []string{"←/→ pan", "w wrap", "r render", "b branch/tag"} {
		if !strings.Contains(footer, want) {
			t.Errorf("Markdown source hints %q lack %q", footer, want)
		}
	}
	m = drive.Press(m, "r")
	footer = lineWith(m, "esc/q close")
	if strings.Contains(footer, "pan") || strings.Contains(footer, "wrap") || !strings.Contains(footer, "r source") {
		t.Errorf("rendered hints = %q", footer)
	}

	m = openPath(t, drive.Press(m, "esc", "h"), "image.bin")
	footer = lineWith(m, "esc/q close")
	if strings.Contains(footer, "pan") || strings.Contains(footer, "wrap") || strings.Contains(footer, " r ") {
		t.Errorf("binary hints = %q", footer)
	}
}

// TestFileViewHighlights opens a Go file and checks it is highlighted once the
// background highlight finishes (press runs the command it starts), while
// the shown text is unchanged.
func TestFileViewHighlights(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	if m.file.colored == nil {
		t.Fatal("Go file was not highlighted")
	}
	if len(m.file.colored) != len(m.file.lines) {
		t.Fatalf("colored %d lines, want %d", len(m.file.colored), len(m.file.lines))
	}
	// The viewport shows the colored lines; their text must still be the source.
	for i, c := range m.file.colored {
		if plain := ansi.Strip(c); plain != m.file.lines[i] {
			t.Fatalf("colored line %d text = %q, want %q", i, plain, m.file.lines[i])
		}
	}
	if !strings.Contains(m.file.colored[0], "\x1b[") {
		t.Errorf("first line is not styled: %q", m.file.colored[0])
	}
	// The viewport must render the colored lines, not the plain ones.
	if !strings.Contains(m.fileVP.View(), "\x1b[38") {
		t.Error("the file viewport shows no color")
	}
}

// TestFileViewNoHighlightWithoutLexer checks a file with no known language is
// left as plain text.
func TestFileViewNoHighlightWithoutLexer(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "crlf.txt")
	if m.file.colored != nil || m.file.lexer != nil || m.highlighting != (renderKey{}) {
		t.Errorf("crlf.txt was highlighted: colored %v lexer %v", m.file.colored != nil, m.file.lexer)
	}
}

// TestFileViewRecolorsOnThemeChange checks a background reported while a
// file is open recolors it, and keeps the plain text until the new colors
// arrive.
func TestFileViewRecolorsOnThemeChange(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	dark := m.file.colored[0]

	m, cmd := m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m.file.colored[0] != dark || m.highlighting != (renderKey{id: m.file.key, dark: false}) {
		t.Fatalf("on the new background: colored changed %v, highlighting %+v; want the old colors kept while light ones are painted",
			m.file.colored[0] != dark, m.highlighting)
	}
	m = drive.Run(m, cmd)
	light := m.file.colored[0]
	if light == dark {
		t.Error("light background did not recolor the file")
	}
	if ansi.Strip(light) != ansi.Strip(dark) {
		t.Error("recolor changed the text")
	}
	if !strings.Contains(m.fileVP.View(), light) {
		t.Error("the viewport does not show the recolored line")
	}
}

// TestFileViewHighlightDropsStaleReply checks a highlight arriving for a
// background, or a file, no longer shown is ignored.
func TestFileViewHighlightDropsStaleReply(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	dark := m.file.colored[0]

	m, cmd := m.Update(tea.BackgroundColorMsg{Color: color.White})
	late := drive.Replies(cmd)
	if len(late) == 0 {
		t.Fatal("no highlight started for the light background")
	}
	back := drive.Send(m, tea.BackgroundColorMsg{Color: color.Black})
	for _, msg := range late {
		back = drive.Send(back, msg)
	}
	if back.file.colored[0] != dark {
		t.Error("colors for the light background arrived after it turned dark again, and were shown")
	}

	other := drive.Press(cursorOn(t, drive.Press(m, "esc"), "src/long.txt"), "enter")
	for _, msg := range late {
		other = drive.Send(other, msg)
	}
	if other.file.path != "src/long.txt" || strings.Contains(plainView(other), "package main") {
		t.Errorf("main.go's colors were shown over %s:\n%s", other.file.path, plainView(other))
	}
}

// TestFileViewHighlightFailureStaysPlain checks a failed highlight leaves the
// file plain, and is not retried on every update.
func TestFileViewHighlightFailureStaysPlain(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	m.file.colored, m.file.color = nil, renderKey{}
	cmd := m.highlightCmd()
	cmd() // let it run; the reply is replaced by a failure
	m, next := m.Update(fileHighlightedMsg{id: m.req.rev.highlight, key: m.highlightWant(), err: errors.New("lexer broke")})
	if m.file.colored != nil || next != nil {
		t.Fatalf("after a failure: colored %v, next cmd %v; want plain and nothing started", m.file.colored != nil, next != nil)
	}
	if m, next = m.Update(drive.Key("j")); next != nil || m.highlighting != (renderKey{}) {
		t.Error("the failed highlight was started again")
	}
}

// TestFileViewHighlightCancelled starts a highlight and checks that each
// way of leaving the file cancels it, while one left alone completes.
func TestFileViewHighlightCancelled(t *testing.T) {
	leave := map[string]func(Model) Model{
		"esc closes the file": func(m Model) Model { return drive.Press(m, "esc") },
		"q closes the file": func(m Model) Model {
			m, _ = m.Update(tea.KeyPressMsg{Code: 'q', Text: "q"})
			return m
		},
		"another file": func(m Model) Model {
			m, _ = m.openFile("crlf.txt")
			return m
		},
		"another revision": func(m Model) Model {
			m, _ = m.pin(m.ref, m.ref.Full)
			return m
		},
		"a newer highlight": func(m Model) Model {
			m.highlightCmd()
			return m
		},
		"nothing": func(m Model) Model { return m },
	}
	for name, move := range leave {
		m := openPath(t, newFileKindsModel(t), "src/main.go")
		cmd := m.highlightCmd()
		move(m)
		msg := cmd().(fileHighlightedMsg)
		if cancelled := errors.Is(msg.err, context.Canceled); cancelled != (name != "nothing") {
			t.Errorf("%s: err = %v", name, msg.err)
		}
	}
}

// TestFooterFitsAndExpands checks hints too long for the line are left out
// behind "? more", least useful first, and ? shows them all over more lines.
func TestFooterFitsAndExpands(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "docs/guide.md")
	footer := lineWith(m, "esc/q close")
	for _, want := range []string{"a blame", "r render", "b branch/tag", "? more"} {
		if !strings.Contains(footer, want) {
			t.Errorf("footer %q lacks %q", footer, want)
		}
	}
	for _, cut := range []string{"g/G", "copy remote"} {
		if strings.Contains(footer, cut) {
			t.Errorf("footer %q keeps %q, which should go first", footer, cut)
		}
	}
	if w := ansi.StringWidth(footer); w > m.width {
		t.Errorf("footer is %d columns on a %d-column screen", w, m.width)
	}

	contentH := m.contentH
	m = drive.Press(m, "?")
	plain := plainView(m)
	for _, want := range []string{"g/G top/bottom", "c copy remote", "esc/q close", "? less"} {
		if !strings.Contains(plain, want) {
			t.Errorf("expanded help lacks %q:\n%s", want, plain)
		}
	}
	if strings.Contains(plain, "? more") || m.contentH >= contentH {
		t.Errorf("expanded help: content height %d (was %d):\n%s", m.contentH, contentH, plain)
	}
	if m = drive.Press(m, "?"); m.contentH != contentH || !strings.Contains(plainView(m), "? more") {
		t.Errorf("second ? did not fold the help back")
	}

	// A screen wide enough for every hint has nothing to expand.
	m, _ = m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	if footer := lineWith(m, "esc/q close"); strings.Contains(footer, "?") || !strings.Contains(footer, "g/G") {
		t.Errorf("wide footer = %q, want every hint and no ?", footer)
	}
}

// TestHelpKeyTypedInHashBox checks ? is text while a commit hash is typed.
func TestHelpKeyTypedInHashBox(t *testing.T) {
	m := drive.Press(newFileKindsModel(t), "b", ":", "?")
	if m.helpOpen || m.hashInput.Value() != "?" {
		t.Errorf("help open %v, input %q; want ? typed into the box", m.helpOpen, m.hashInput.Value())
	}
}

// TestFileViewPanReachesLineEnd checks the widest line of long.txt can be
// scrolled to its end despite the gutter (see sidePad).
func TestFileViewPanReachesLineEnd(t *testing.T) {
	if m := panRight(openPath(t, newFileKindsModel(t), "src/long.txt")); !panAtEnd(m) {
		t.Errorf("panned to the end: %q, want the line's last digits", lineWith(m, "2 │"))
	}
}

// panRight pans the file view far enough right to reach long.txt's end.
func panRight(m Model) Model {
	for range 60 {
		m = drive.Press(m, "l")
	}
	return m
}

// panAtEnd reports whether the view shows the end of long.txt's long line.
func panAtEnd(m Model) bool {
	return strings.HasSuffix(strings.TrimRight(lineWith(m, "2 │"), " "), "0123456789")
}
