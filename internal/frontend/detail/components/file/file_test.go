// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file_test

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/scaling"
)

// sizes are the screen's limits, the configuration's defaults.
var sizes = limits.Limits{
	FileSize:   git_util.FileSize,
	RenderSize: git_util.RenderSize,
}

// styles tell the find's matches apart; the rest are plain.
var styles = file.Styles{
	FindHit:     lipgloss.NewStyle().Foreground(palette.Bright).Background(palette.Subtle),
	FindCurrent: lipgloss.NewStyle().Foreground(palette.Black).Background(palette.Yellow),
	FindLabel:   lipgloss.NewStyle().Padding(0, 1),
}

// repo builds a fixture and opens it, with its history newest first.
func repo(t testing.TB, build func(billy.Filesystem, string) *git_util.Builder) (*git.Repository, []git.Commit) {
	t.Helper()
	fs := memfs.New()
	if err := build(fs, "repo").Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	walk, err := r.Log(context.Background(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer walk.Close()
	commits, err := walk.Next(context.Background(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return r, commits
}

// host stands in for the screen: it shows the view's notices until the next
// key, keeps what the view asks of it, and lets the view work after every
// update.
type host struct {
	m      file.Model
	r      file.Reader
	notice string
	asked  []tea.Msg // CloseMsg, MissingMsg, DiffMsg and JumpMsg, in order
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		h.notice = ""
	case file.NoticeMsg:
		h.notice = msg.Text
		return h, nil
	case file.CloseMsg, file.MissingMsg, file.DiffMsg, file.JumpMsg:
		h.asked = append(h.asked, msg)
		return h, nil
	}
	var cmd, work tea.Cmd
	h.m, cmd = h.m.Update(msg)
	h.m, work = h.m.Work()
	return h, tea.Batch(cmd, work)
}

// last is the last thing the view asked of the screen, or nil.
func (h host) last() tea.Msg {
	if len(h.asked) == 0 {
		return nil
	}
	return h.asked[len(h.asked)-1]
}

// newHost is a 100×30 view on r, with its jobs in t's context.
func newHost(t *testing.T, r file.Reader) host {
	return host{m: file.New(t.Context(), styles, sizes).SetDark(true).SetSize(100, 30), r: r}
}

// show opens p at rev and lets it load and work.
func (h host) show(p, rev string) host {
	h.m = h.m.Open(p)
	return h.at(rev)
}

// at moves the open file to rev, as the screen does when it pins another
// revision.
func (h host) at(rev string) host {
	h.m = h.m.Reset()
	return h.load(rev)
}

// load loads the open file at rev.
func (h host) load(rev string) host {
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(h.r, rev)
	return drive.Run(h, cmd)
}

// work lets the view start its jobs and runs them.
func (h host) work() host {
	var cmd tea.Cmd
	h.m, cmd = h.m.Work()
	return drive.Run(h, cmd)
}

// open opens p at HEAD of a fixture.
func open(t *testing.T, build func(billy.Filesystem, string) *git_util.Builder, p string) host {
	t.Helper()
	r, commits := repo(t, build)
	h := newHost(t, r).show(p, commits[0].Hash)
	if v := view(h); strings.Contains(v, "Loading…") {
		t.Fatalf("%s did not load:\n%s", p, v)
	}
	return h
}

// openText opens a one-file repository holding s at f.txt.
func openText(t *testing.T, s string) host {
	t.Helper()
	return open(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("f.txt", s).Commit("text")
	}, "f.txt")
}

// raw is what the view shows: the path line, its rule and the content.
func raw(h host) string { return h.m.Bar(h.notice) + "\n" + h.m.View() }

// view is what the view shows as text, without the lines' trailing blanks.
func view(h host) string {
	lines := strings.Split(ansi.Strip(raw(h)), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// bar is the path line.
func bar(h host) string { return strings.TrimRight(strings.Split(view(h), "\n")[0], " ") }

// top is the first row of the content.
func top(h host) string {
	return strings.TrimRight(strings.Split(ansi.Strip(h.m.View()), "\n")[0], " ")
}

func lineWith(h host, s string) string {
	for _, l := range strings.Split(view(h), "\n")[2:] {
		if strings.Contains(l, s) {
			return strings.TrimRight(l, " ")
		}
	}
	return ""
}

func hasHint(h host, key, desc string) bool {
	for _, b := range h.m.Hints() {
		if b.Key == key && b.Desc == desc {
			return true
		}
	}
	return false
}

// moveFixture has a file that exists on both revisions (kept.txt, 100 lines
// in the first commit, rewritten after it), and one only in the first
// (gone/deep/old.txt, whose whole directory is removed later).
func moveFixture(fs billy.Filesystem, rel string) *git_util.Builder {
	return git_util.NewBareRepo(fs, rel).
		Write("kept.txt", "one\n"+strings.Repeat("more\n", 99)).
		Write("gone/deep/old.txt", "old\n").
		Write("other.txt", "x\n").
		Commit("first").
		Write("kept.txt", "changed\n").
		Remove("gone/deep/old.txt").
		Commit("second")
}

// TestOpens checks the path line and the text, numbered with tabs expanded.
func TestOpens(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/main.go")
	if b := bar(h); b != "/src/main.go  7 lines · 63 B" {
		t.Errorf("path line = %q, want the path, the line count and the size", b)
	}
	if l := top(h); l != "1 │ package main" {
		t.Errorf("first line = %q, want it numbered", l)
	}
	// Tabs are expanded up front, not left to the terminal, so line widths
	// (and how far a line scrolls sideways) are right.
	if l := lineWith(h, "Println"); l != `6 │     fmt.Println("hi")` {
		t.Errorf("indented line = %q, want the tab expanded to 4 spaces", l)
	}
	if lines := strings.Split(h.m.View(), "\n"); len(lines) != 30 {
		t.Errorf("content is %d lines, want the height set", len(lines))
	}
	if !h.m.IsOpen() || h.m.Path() != "src/main.go" {
		t.Errorf("open %v on %q", h.m.IsOpen(), h.m.Path())
	}
}

// TestLoading checks the view says so until the file arrives, and a file
// opened while closed or without a revision loads nothing.
func TestLoading(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	h := newHost(t, r)
	if _, cmd := h.m.Load(r, commits[0].Hash); cmd != nil {
		t.Error("a closed view loaded")
	}
	h.m = h.m.Open("crlf.txt")
	if _, cmd := h.m.Load(r, ""); cmd != nil {
		t.Error("loaded without a revision")
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	if !strings.Contains(view(h), "Loading…") {
		t.Errorf("before the file arrives:\n%s", view(h))
	}
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a second load started while the first runs")
	}
	h = drive.Run(h, cmd)
	if l := top(h); l != "1 │ first" || lineWith(h, "2 │ second") == "" || !strings.HasPrefix(bar(h), "/crlf.txt  2 lines") {
		t.Errorf("CRLF lines: %q\n%s", l, view(h))
	}
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a loaded file was loaded again")
	}
}

// TestNonText checks the notes shown for files that are not text, and the
// errors that keep a file from loading.
func TestNonText(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	for p, want := range map[string]string{
		"empty.txt":  "(empty file)",
		"image.bin":  "Binary file not shown.",
		"big.log":    "File is too large to display (over 1 MiB).",
		"link":       "Symbolic link to src/main.go",
		"vendor/lib": "Submodule at commit " + git_util.FileKindsSubmoduleCommit,
	} {
		if h := newHost(t, r).show(p, commits[0].Hash); top(h) != want {
			t.Errorf("%s: shows %q, want %q", p, top(h), want)
		}
	}
	if h := newHost(t, failingBlobs{r}).show("crlf.txt", commits[0].Hash); !strings.Contains(view(h), "Failed to load file:\ndisk on fire") {
		t.Errorf("a failed read:\n%s", view(h))
	}
	if h := newHost(t, r).show("image.bin", commits[0].Hash); bar(h) != "/image.bin  8 B" {
		t.Errorf("binary path line = %q", bar(h))
	}
}

type failingBlobs struct{ *git.Repository }

func (failingBlobs) Blob(context.Context, string, int64) ([]byte, error) {
	return nil, errors.New("disk on fire")
}

// TestScrolls checks vertical scrolling in a file longer than the view.
func TestScrolls(t *testing.T) {
	h := open(t, git_util.LongReadme, "README.md")
	if h = drive.Press(h, "j", "j"); !strings.HasPrefix(top(h), "  3 │") {
		t.Errorf("after j j the top line is %q, want line 3", top(h))
	}
	if h = drive.Press(h, "k"); !strings.HasPrefix(top(h), "  2 │") {
		t.Errorf("after k the top line is %q, want line 2", top(h))
	}
	if h = drive.Press(h, "G"); !strings.Contains(view(h), "lantern is released") {
		t.Errorf("after G the last line is not shown:\n%s", view(h))
	}
	if h = drive.Press(h, "g"); !strings.HasPrefix(top(h), "  1 │") {
		t.Errorf("after g the top line is %q", top(h))
	}
}

// TestWrapsLongLineAtOnce checks a line of near a megabyte, minified code,
// wraps and is drawn in time growing with it, not its square, and is
// scrolled through wrapped.
func TestWrapsLongLineAtOnce(t *testing.T) {
	const reps = (900 << 10) / 28
	text := func(n int) string { return "start\n" + strings.Repeat("function(a,b){return a+b};é", n) + "\nend\n" }
	browse := func(h host) host {
		h = drive.Press(h, "w")
		for range 5 {
			h = drive.Press(h, "j")
			_ = view(h)
		}
		return h
	}
	hosts := map[int]host{}
	for _, n := range []int{reps / 8, reps} {
		hosts[n] = openText(t, text(n))
	}
	scaling.Linear(t, reps/8, func(n int) { browse(hosts[n]) })
	h := browse(hosts[reps])
	if v := view(h); !strings.Contains(v, "function(a,b)") || strings.Contains(v, "1 │ start") {
		t.Errorf("not scrolled through the wrapped line:\n%s", v)
	}
	h = drive.Press(h, "G")
	if v := view(h); !strings.Contains(v, "3 │ end") {
		t.Errorf("the end is not after the wrapped line:\n%s", v)
	}
}

// TestPansAndWraps checks a long line scrolls sideways, and wraps instead
// with w.
func TestPansAndWraps(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/long.txt")
	if !hasHint(h, "←/→", "pan") || !hasHint(h, "w", "wrap") {
		t.Errorf("hints = %+v", h.m.Hints())
	}
	if h = drive.Press(h, "l", "l"); !strings.HasPrefix(lineWith(h, "6789"), "2 │ 23456789") {
		t.Errorf("after l l the long line reads %q, want it to start 12 columns in", lineWith(h, "6789"))
	}
	if h = drive.Press(h, "h"); !strings.HasPrefix(lineWith(h, "6789"), "2 │ 6789") {
		t.Errorf("after h the long line reads %q, want it 6 columns in", lineWith(h, "6789"))
	}

	h = drive.Press(h, "w")
	// The 300-column line wraps under a blank gutter, before "end" on line 3.
	var cont, end bool
	for _, l := range strings.Split(view(h), "\n") {
		cont = cont || strings.HasPrefix(l, "  │ ")
		end = end || strings.HasPrefix(l, "3 │ end")
	}
	if !cont || !end || hasHint(h, "←/→", "pan") || !hasHint(h, "w", "no wrap") {
		t.Errorf("wrapped view lacks a continuation line or line 3:\n%s", view(h))
	}
	// Wrapped, then narrower or wider: the line is wrapped again, whole.
	for _, width := range []int{60, 140} {
		h.m = h.m.SetSize(width, 30)
		var joined strings.Builder
		for _, l := range strings.Split(view(h), "\n") {
			if ansi.StringWidth(l) > width {
				t.Errorf("width %d: a row of %d columns: %q", width, ansi.StringWidth(l), l)
			}
			if _, after, ok := strings.Cut(l, "│ "); ok && !strings.HasPrefix(l, "1 ") && !strings.HasPrefix(l, "3 ") {
				joined.WriteString(strings.TrimRight(after, " "))
			}
		}
		if got := joined.String(); len(got) != 300 {
			t.Errorf("width %d: the wrapped line is %d columns, not 300:\n%s", width, len(got), view(h))
		}
	}
	if h = drive.Press(h, "w"); lineWith(h, "3 │ end") == "" || strings.Contains(view(h), "\n  │ ") {
		t.Errorf("a second w did not unwrap:\n%s", view(h))
	}
}

// TestPanReachesLineEnd checks the widest line can be scrolled to its end
// despite the gutter (see pane.SidePad).
func TestPanReachesLineEnd(t *testing.T) {
	if h := panRight(open(t, git_util.FileKinds, "src/long.txt")); !panAtEnd(h) {
		t.Errorf("panned to the end: %q, want the line's last digits", lineWith(h, "2 │"))
	}
}

// panRight pans far enough right to reach long.txt's end.
func panRight(h host) host {
	return drive.Press(h, strings.Split(strings.Repeat("l", 60), "")...)
}

// panAtEnd reports whether the view shows the end of long.txt's long line.
func panAtEnd(h host) bool {
	return strings.HasSuffix(lineWith(h, "2 │"), "0123456789")
}

// TestRendersMarkdown checks r switches a Markdown file between its source
// and its rendering, made in the background, and does nothing for others.
func TestRendersMarkdown(t *testing.T) {
	h := open(t, git_util.FileKinds, "docs/guide.md")
	if !strings.Contains(view(h), "*emphasis*") || !hasHint(h, "r", "render") {
		t.Fatalf("source view lacks the raw Markdown:\n%s", view(h))
	}
	h = drive.Press(h, "r")
	v := view(h)
	if strings.Contains(v, "*emphasis*") || !strings.Contains(v, "emphasis") || strings.Contains(v, "1 │") {
		t.Errorf("rendered view still shows source or line numbers:\n%s", v)
	}
	if !hasHint(h, "r", "source") || hasHint(h, "←/→", "pan") || hasHint(h, "w", "wrap") {
		t.Errorf("rendered hints = %+v", h.m.Hints())
	}
	if h = drive.Press(h, "w"); strings.Contains(view(h), "*emphasis*") || hasHint(h, "w", "no wrap") {
		t.Error("w wrapped a rendering")
	}
	if h = drive.Press(h, "r"); !strings.Contains(view(h), "*emphasis*") {
		t.Error("a second r did not return to the source")
	}

	h = open(t, git_util.FileKinds, "src/main.go")
	if h = drive.Press(h, "r"); lineWith(h, "1 │ package main") == "" || hasHint(h, "r", "render") {
		t.Error("r rendered a Go file")
	}
}

// TestMarkdownRendersInBackground checks a Markdown file shown rendered
// waits for its rendering, renders at one width at a time, and keeps the
// last one on screen while a resize renders it again.
func TestMarkdownRendersInBackground(t *testing.T) {
	h := open(t, git_util.FileKinds, "docs/guide.md")
	h, cmd := h.Update(drive.Key("r"))
	if !strings.Contains(view(h), "Rendering…") || cmd == nil {
		t.Fatalf("r: no note or no render started:\n%s", view(h))
	}
	if _, again := h.m.Work(); again != nil {
		t.Error("a second render started while the first runs")
	}
	// A render at another width waits for the one under way.
	if _, late := h.m.SetSize(120, 30).Work(); late != nil {
		t.Error("a render at another width started while the first runs")
	}
	if h = drive.Run(h, cmd); strings.Contains(view(h), "Rendering…") || strings.Contains(view(h), "*emphasis*") {
		t.Fatalf("the rendering did not arrive:\n%s", view(h))
	}

	h.m = h.m.SetSize(70, 30)
	h, cmd = h.Update(nil)
	if strings.Contains(view(h), "Rendering…") || cmd == nil {
		t.Errorf("resize: the last rendering was not kept, or no render started:\n%s", view(h))
	}
}

// TestRendersOneAtATimeAcrossRevisions checks the render under way holds
// up the next one even as the file is loaded at another revision, and the
// one for that revision runs once it is done.
func TestRendersOneAtATimeAcrossRevisions(t *testing.T) {
	r, commits := repo(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("a.md", "*one*\n").Commit("one").Write("a.md", "*two*\n").Commit("two")
	})
	h := newHost(t, r).show("a.md", commits[0].Hash) // "two"
	h, first := h.Update(drive.Key("r"))
	if first == nil {
		t.Fatal("r started no render")
	}
	// The screen pins another revision while it runs.
	h.m = h.m.Reset()
	var load tea.Cmd
	h.m, load = h.m.Load(r, commits[1].Hash)
	var work tea.Cmd
	h.m, _ = h.m.Update(load())
	h.m, work = h.m.Work()
	for _, msg := range drive.Replies(work) { // a second render's, if it ran
		h.m, _ = h.m.Update(msg)
	}
	if !strings.Contains(view(h), "Rendering…") {
		t.Fatalf("a second render ran beside the first:\n%s", view(h))
	}
	h = drive.Run(h, first) // dropped: the one for this revision runs
	if v := view(h); strings.Contains(v, "Rendering…") || strings.Contains(v, "*one*") || !strings.Contains(v, "one") {
		t.Errorf("not rendered at the revision shown:\n%s", v)
	}
}

// countingHighlighter counts the highlights asked for and paints with
// paint.
type countingHighlighter struct {
	n     atomic.Int32
	paint file.Highlighter
}

func (c *countingHighlighter) highlight(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error) {
	c.n.Add(1)
	return c.paint(ctx, lexer, lines, dark)
}

// TestHighlights checks a Go file is painted once its highlight arrives,
// with its text unchanged, and a file in no known language is not.
func TestHighlights(t *testing.T) {
	h := open(t, git_util.FileKinds, "src/main.go")
	if !strings.Contains(h.m.View(), "\x1b[38") {
		t.Errorf("the Go file was not highlighted:\n%q", h.m.View())
	}
	if lineWith(h, "1 │ package main") == "" {
		t.Error("highlighting changed the text")
	}

	r, commits := repo(t, git_util.FileKinds)
	c := &countingHighlighter{paint: func(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error) {
		return highlight.Highlight(ctx, lexer, lines, dark, sizes.RenderSize)
	}}
	h = newHost(t, r)
	h.m = h.m.WithHighlighter(c.highlight)
	if h = h.show("crlf.txt", commits[0].Hash); c.n.Load() != 0 {
		t.Error("crlf.txt was highlighted")
	}
}

// TestRecolors checks a new background recolors the file, keeping the old
// colors until the new ones arrive, and drops colors for a background, or a
// file, no longer shown.
func TestRecolors(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	h := newHost(t, r).show("src/main.go", commits[0].Hash)
	dark := raw(h)

	h.m = h.m.SetDark(false)
	h, cmd := h.Update(nil)
	if raw(h) != dark || cmd == nil {
		t.Fatal("on the new background the old colors were dropped, or no highlight started")
	}
	late := drive.Replies(cmd)

	back := h
	back.m = back.m.SetDark(true)
	back = back.work()
	for _, msg := range late {
		back = drive.Send(back, msg)
	}
	if raw(back) != dark {
		t.Error("colors for the light background arrived after it turned dark again, and were shown")
	}

	other := h
	other.m = other.m.Open("src/long.txt")
	other = other.at(commits[0].Hash)
	for _, msg := range late {
		other = drive.Send(other, msg)
	}
	if strings.Contains(view(other), "package main") {
		t.Errorf("main.go's colors were shown over long.txt:\n%s", view(other))
	}

	for _, msg := range late {
		h = drive.Send(h, msg)
	}
	if light := raw(h); light == dark || ansi.Strip(light) != ansi.Strip(dark) {
		t.Error("the light background did not recolor the file, or changed its text")
	}
}

// TestHighlightFailureStaysPlain checks a failed highlight leaves the file
// plain, and is not tried again.
func TestHighlightFailureStaysPlain(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	c := &countingHighlighter{paint: func(context.Context, chroma.Lexer, []string, bool) ([]string, error) {
		return nil, errors.New("lexer broke")
	}}
	h := newHost(t, r)
	h.m = h.m.WithHighlighter(c.highlight)
	h = drive.Press(h.show("src/main.go", commits[0].Hash), "j", "j")
	if strings.Contains(h.m.View(), "\x1b[38") || lineWith(h, "package main") == "" || c.n.Load() != 1 {
		t.Errorf("highlighted %d times; want once, and the file plain:\n%s", c.n.Load(), view(h))
	}
}

// blockingHighlighter holds every highlight until its context is done or it
// is released, and reports how each ended.
type blockingHighlighter struct {
	release chan struct{}
	ended   chan error
}

func newBlockingHighlighter() *blockingHighlighter {
	return &blockingHighlighter{release: make(chan struct{}), ended: make(chan error, 16)}
}

func (b *blockingHighlighter) highlight(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error) {
	select {
	case <-ctx.Done():
		b.ended <- ctx.Err()
		return nil, ctx.Err()
	case <-b.release:
		b.ended <- nil
		return highlight.Highlight(ctx, lexer, lines, dark, sizes.RenderSize)
	}
}

// ending waits for a job to end, failing after a while.
func ending(t *testing.T, ended chan error, release chan struct{}) error {
	t.Helper()
	select {
	case err := <-ended:
		return err
	case <-time.After(5 * time.Second):
		close(release)
		t.Fatal("the job was not cancelled")
		return nil
	}
}

// TestHighlightCancelled checks each way of leaving the file cancels its
// highlight, while one left alone completes.
func TestHighlightCancelled(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	for name, move := range map[string]func(file.Model) file.Model{
		"closing":            func(m file.Model) file.Model { return m.Close() },
		"another file":       func(m file.Model) file.Model { return m.Open("crlf.txt") },
		"another revision":   func(m file.Model) file.Model { return m.Reset() },
		"another background": func(m file.Model) file.Model { m, _ = m.SetDark(false).Work(); return m },
	} {
		b := newBlockingHighlighter()
		h := newHost(t, r)
		h.m = h.m.WithHighlighter(b.highlight).Open("src/main.go")
		var cmd tea.Cmd
		h.m, cmd = h.m.Load(r, commits[0].Hash)
		h.m, _ = h.m.Update(drive.Replies(cmd)[0])
		h.m, cmd = h.m.Work()
		go cmd()
		move(h.m)
		if err := ending(t, b.ended, b.release); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: the highlight ended with %v", name, err)
		}
		close(b.release)
	}

	b := newBlockingHighlighter()
	h := newHost(t, r)
	h.m = h.m.WithHighlighter(b.highlight)
	close(b.release)
	if h = h.show("src/main.go", commits[0].Hash); <-b.ended != nil || !strings.Contains(h.m.View(), "\x1b[38") {
		t.Error("a highlight left alone did not complete")
	}
}

// TestJobsStopWithTheContext checks the view's jobs run in its context.
func TestJobsStopWithTheContext(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := host{m: file.New(ctx, styles, sizes).SetSize(100, 30), r: r}
	if h = h.show("crlf.txt", commits[0].Hash); !strings.Contains(view(h), "Failed to load file:\n"+context.Canceled.Error()) {
		t.Errorf("loading in a cancelled context:\n%s", view(h))
	}
}

// TestStaleLoad checks a load for a file or revision no longer shown is
// dropped.
func TestStaleLoad(t *testing.T) {
	r, commits := repo(t, moveFixture)
	for _, order := range drive.Orders(2) {
		// Afresh for each order: a load done stops its job, whose context
		// a copy of the view shares.
		h := newHost(t, r)
		h.m = h.m.Open("kept.txt")
		var old, cmd tea.Cmd
		h.m, old = h.m.Load(r, commits[1].Hash)
		h.m = h.m.Reset()
		h.m, cmd = h.m.Load(r, commits[0].Hash)
		held := drive.Hold(h, tea.Batch(old, cmd))
		held.Deliver(order...)
		if got := held.Settle(); top(got) != "1 │ changed" {
			t.Errorf("replies in order %v showed %q", order, top(got))
		}
	}
}

// TestFollowsRevision checks a file moved to another revision shows that
// revision's content, scrolled where it is restored to, and keeps its modes.
func TestFollowsRevision(t *testing.T) {
	r, commits := repo(t, moveFixture)
	h := drive.Press(newHost(t, r).show("kept.txt", commits[1].Hash), "w")
	if top(h) != "  1 │ one" {
		t.Fatalf("first commit: %q", top(h))
	}
	h = drive.Press(h, "j", "j", "j")
	place := h.m.Place()
	if place != (file.Place{Path: "kept.txt", Offset: 3}) {
		t.Errorf("Place = %+v", place)
	}
	if h = h.at(commits[0].Hash); top(h) != "1 │ changed" || !hasHint(h, "w", "no wrap") {
		t.Errorf("second commit: %q, hints %+v; want its content, still wrapped", top(h), h.m.Hints())
	}

	h.m = h.m.Resume(place)
	if h = h.load(commits[1].Hash); top(h) != "  4 │ more" {
		t.Errorf("resumed at %q, want line 4 on top", top(h))
	}
	h.m = h.m.Reset().Restore(10)
	if h = h.load(commits[1].Hash); top(h) != " 11 │ more" {
		t.Errorf("restored at %q, want line 11 on top", top(h))
	}
	if h.m.Resume(file.Place{}).IsOpen() {
		t.Error("resuming no file left the view open")
	}
}

// TestMissing checks a file the revision does not have asks the screen to
// list its nearest directory.
func TestMissing(t *testing.T) {
	r, commits := repo(t, moveFixture)
	h := newHost(t, r).show("gone/deep/old.txt", commits[1].Hash)
	want := file.MissingMsg{
		Rev:  commits[0].Hash,
		Path: "gone/deep/old.txt",
	}
	if h = h.at(commits[0].Hash); h.last() != want {
		t.Errorf("asked %+v, want the missing file and the root", h.asked)
	}
}

// countingTree counts the directory listings asked for.
type countingTree struct {
	*git.Repository
	n atomic.Int32
}

func (c *countingTree) Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error) {
	c.n.Add(1)
	return c.Repository.Tree(ctx, rev, dir)
}

// TestOpenEntrySkipsTree checks a file opened from a listing is read through
// the entry listed, at the revision it was listed at, while it is looked up
// anywhere else.
func TestOpenEntrySkipsTree(t *testing.T) {
	r, commits := repo(t, moveFixture)
	trees := &countingTree{Repository: r}
	entries, err := r.Tree(t.Context(), commits[0].Hash, "")
	if err != nil {
		t.Fatal(err)
	}
	var kept git.TreeEntry
	for _, e := range entries {
		if e.Path == "kept.txt" {
			kept = e
		}
	}
	h := newHost(t, trees)
	h.m = h.m.OpenEntry(kept, commits[0].Hash)
	if h = h.at(commits[0].Hash); trees.n.Load() != 0 || top(h) != "1 │ changed" {
		t.Errorf("opening from the listing listed %d directories, shows %q", trees.n.Load(), top(h))
	}
	if h = h.at(commits[1].Hash); trees.n.Load() == 0 || top(h) != "  1 │ one" {
		t.Errorf("at another revision: %d listings, shows %q; want it looked up", trees.n.Load(), top(h))
	}
}

// TestKeysAskTheScreen checks esc and q ask to close the view and d for the
// diff of the revision on the file.
func TestKeysAskTheScreen(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	h := newHost(t, r).show("src/main.go", commits[0].Hash)
	for _, k := range []string{"esc", "q"} {
		if got := drive.Press(h, k).last(); got != (file.CloseMsg{Path: "src/main.go"}) {
			t.Errorf("%s asked %+v", k, got)
		}
	}
	if got := drive.Press(h, "d").last(); got != (file.DiffMsg{Commit: commits[0].Hash, Path: "src/main.go"}) {
		t.Errorf("d asked %+v", got)
	}
	if got := drive.Press(h.at(""), "d").last(); got != nil {
		t.Errorf("d without a revision asked %+v", got)
	}
	if _, cmd := h.m.Close().Update(drive.Key("esc")); cmd != nil {
		t.Error("a closed view took a key")
	}
}

// TestHints checks the hints follow what the file can do, with the screen's
// own before esc.
func TestHints(t *testing.T) {
	h := open(t, git_util.FileKinds, "image.bin")
	for _, b := range h.m.Hints() {
		switch b.Desc {
		case "pan", "wrap", "render", "blame", "find":
			t.Errorf("binary hints offer %s", b.Desc)
		}
	}
	extra := keyhint.Bind("b", "branch/tag")
	hints := h.m.Hints(extra)
	if n := len(hints); n < 2 || hints[n-2] != extra || hints[n-1].Key != "esc/q" || hints[n-1].Desc != "close" {
		t.Errorf("hints = %+v, want the screen's before esc/q close", hints)
	}
}

// TestBarHeight checks that BarHeight is how many lines Bar renders, loading
// and loaded, with a notice and a find, at any width.
func TestBarHeight(t *testing.T) {
	r, commits := repo(t, git_util.FileKinds)
	h := newHost(t, r)
	h.m = h.m.Open("crlf.txt")
	// The path line and the rule, whatever the path line holds.
	check := func(state string, h host, has string) {
		t.Helper()
		if got := h.m.BarHeight(); got != 2 {
			t.Errorf("%s: BarHeight = %d, want 2", state, got)
		}
		for _, notice := range []string{"", "a note"} {
			bar := h.m.Bar(notice)
			if got := strings.Count(bar, "\n") + 1; got != 2 {
				t.Errorf("%s, notice %q: Bar has %d lines, want 2:\n%s", state, notice, got, ansi.Strip(bar))
			}
			if line := ansi.Strip(bar); !strings.Contains(line, has) || !strings.Contains(line, notice) {
				t.Errorf("%s, notice %q: Bar has no %q:\n%s", state, notice, has, line)
			}
		}
	}
	check("loading", h, "/crlf.txt")
	h = h.load(commits[0].Hash)
	check("loaded", h, "/crlf.txt")
	typing := drive.Press(h, ":", "s")
	check("typing a find", typing, "find")
	found := drive.Press(typing, "enter")
	check("finding", found, `"s": 1/2`)
	found.m = found.m.SetSize(5, 30)
	check("narrow", found, `"s": 1/2`)
}
