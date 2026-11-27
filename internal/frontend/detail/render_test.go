// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestReadmeRendersInBackground checks the README is rendered by a command,
// with a note in its place until the rendering arrives, and that a rendering
// no longer wanted is dropped.
func TestReadmeRendersInBackground(t *testing.T) {
	m := newFileTreeModel(t)
	shown := m.readmeView()
	m.readmeKey, m.readmeDoing = renderKey{}, renderKey{} // as if just loaded

	if !strings.Contains(plainView(m), "Rendering…") {
		t.Errorf("no note while the README renders:\n%s", plainView(m))
	}
	m, cmd := m.Update(nil)
	if cmd == nil || m.readmeDoing != m.readmeWant() {
		t.Fatalf("no render started: cmd %v, doing %+v", cmd != nil, m.readmeDoing)
	}
	if _, again := m.Update(nil); again != nil {
		t.Error("a second render started while the first runs")
	}

	stale := cmd().(markdownRenderedMsg)
	stale.key.width++
	stale.out = "stale"
	if m, _ = m.Update(stale); m.readmeKey == stale.key || strings.Contains(m.readmeView(), "stale") {
		t.Error("a rendering at another width was shown")
	}
	if m = drive.Run(m, cmd); m.readmeKey != m.readmeWant() || m.readmeView() != shown {
		t.Error("the rendering did not arrive")
	}
}

// TestReadmeKeepsScrollOnResize scrolls a long README and checks that a
// resize re-wraps it at the new width without jumping back to the top.
func TestReadmeKeepsScrollOnResize(t *testing.T) {
	var long strings.Builder
	long.WriteString("# long\n\n")
	for i := range 200 {
		fmt.Fprintf(&long, "paragraph %d\n\n", i)
	}
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.NewBareRepo(fs, "repo").Write("README.md", long.String()).Commit("docs").Err()
	}, metadata.Repo{Name: "long", Path: "repo"})

	top := plainView(m)
	for range 50 {
		m = drive.Press(m, "j")
	}
	if m.readme.YOffset() == 0 {
		t.Fatal("README did not scroll")
	}
	if want := strings.TrimSpace(ansi.Strip(m.readmeLines[m.readme.YOffset()])); plainView(m) == top || !strings.Contains(plainView(m), want) {
		t.Fatalf("the view did not follow the scroll to %q:\n%s", want, plainView(m))
	}
	m, cmd := m.Update(tea.WindowSizeMsg{Width: 90, Height: 30})
	if !strings.Contains(plainView(m), "paragraph") {
		t.Errorf("the README was not kept on screen while it re-renders:\n%s", plainView(m))
	}
	if m = drive.Run(m, cmd); m.readmeKey.width != 88 {
		t.Errorf("README rendered at width %d, want 88", m.readmeKey.width)
	}
	if m.readme.YOffset() == 0 {
		t.Error("resize scrolled the README back to the top")
	}
}

// TestBackgroundChangeRestyles checks a newly reported background re-renders
// the README in the matching style.
func TestBackgroundChangeRestyles(t *testing.T) {
	m := newFileTreeModel(t)
	dark := m.readmeView()
	m, cmd := m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m = drive.Run(m, cmd); m.readmeKey.dark || m.readmeView() == dark {
		t.Errorf("README not re-rendered for a light background (key %+v)", m.readmeKey)
	}
	if ansi.Strip(m.readmeView()) != ansi.Strip(dark) {
		t.Error("the light rendering has different text")
	}
}

// TestFileMarkdownRendersInBackground checks a Markdown file shown rendered
// waits for its rendering, and keeps the last one on screen while a resize
// re-renders it.
func TestFileMarkdownRendersInBackground(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "docs/guide.md")
	m, cmd := m.Update(drive.Key("r"))
	if !strings.Contains(plainView(m), "Rendering…") || cmd == nil {
		t.Fatalf("r: no note or no render started:\n%s", plainView(m))
	}
	if _, again := m.Update(nil); again != nil {
		t.Error("a second render started while the first runs")
	}
	stale := cmd().(markdownRenderedMsg)
	stale.key.width++
	stale.out = "stale"
	if m, _ = m.Update(stale); m.file.md == "stale" {
		t.Error("a rendering at another width was shown")
	}
	if m = drive.Run(m, cmd); strings.Contains(plainView(m), "Rendering…") || strings.Contains(plainView(m), "*emphasis*") {
		t.Fatalf("the rendering did not arrive:\n%s", plainView(m))
	}

	m, cmd = m.Update(tea.WindowSizeMsg{Width: 70, Height: 30})
	if strings.Contains(plainView(m), "Rendering…") || cmd == nil {
		t.Errorf("resize: the last rendering was not kept, or no render started:\n%s", plainView(m))
	}
	if m = drive.Run(m, cmd); m.file.mdKey.width != 68 {
		t.Errorf("rendered at width %d, want 68", m.file.mdKey.width)
	}
}

// TestHighlightForBackgroundBack checks a highlight for a background that has
// changed back before it finished is cancelled, as the colors shown are right
// again.
func TestHighlightForBackgroundBack(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	m, cmd := m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m.highlighting == (renderKey{}) {
		t.Fatal("no highlight for the light background")
	}
	cmds := []tea.Cmd{cmd} // the highlight, and the README's re-render
	if batch, ok := cmd().(tea.BatchMsg); ok {
		cmds = batch
	}
	if m, _ = m.Update(tea.BackgroundColorMsg{Color: color.Black}); m.highlighting != (renderKey{}) {
		t.Errorf("still highlighting for %+v", m.highlighting)
	}
	for _, c := range cmds {
		if msg, ok := c().(fileHighlightedMsg); ok && msg.err == nil {
			t.Error("the light highlight was not cancelled")
		}
	}
}

// TestLeaveStopsBackgroundWork checks leaving the screen with a file open
// cancels a running highlight and starts nothing more. (A key leaves only from
// the tabs, since esc and q close the file first; leave is what that key runs.)
func TestLeaveStopsBackgroundWork(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	m.file.colored, m.file.color = nil, renderKey{}
	running := m.highlightCmd()

	m, cmd := m.leave()
	if _, ok := cmd().(BackMsg); !ok {
		t.Fatalf("q started more than leaving: %T", cmd())
	}
	if msg := running().(fileHighlightedMsg); msg.err == nil {
		t.Error("the running highlight was not cancelled")
	}
	if _, cmd = m.Update(tea.WindowSizeMsg{Width: 90, Height: 30}); cmd != nil {
		t.Error("the left screen started background work")
	}
}

// TestLoadsStopWithTheScreen checks a load that has not run yet gives up once
// the user has left the screen, or once the session has ended.
func TestLoadsStopWithTheScreen(t *testing.T) {
	for name, end := range map[string]func(*Model, context.CancelFunc){
		"left":          func(m *Model, _ context.CancelFunc) { *m, _ = m.leave() },
		"session ended": func(_ *Model, endSession context.CancelFunc) { endSession() },
	} {
		t.Run(name, func(t *testing.T) {
			session, endSession := context.WithCancel(t.Context())
			defer endSession()
			m := newModelIn(t, session, builder(git_util.FileTree), metadata.Repo{Name: "file-tree", Path: "repo"})
			load := m.loadTreeCmd("")

			end(&m, endSession)
			if msg := load().(treeLoadedMsg); !errors.Is(msg.err, context.Canceled) {
				t.Errorf("the listing returned %d entries, %v; want context.Canceled", len(msg.entries), msg.err)
			}
		})
	}
}

// countingTree counts the directory listings asked for.
type countingTree struct {
	Git
	n atomic.Int32
}

func (c *countingTree) Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error) {
	c.n.Add(1)
	return c.Git.Tree(ctx, rev, dir)
}

// TestOpenFromListingSkipsTree checks a file opened from the Code listing is
// read through the entry already listed, while one restored at another
// revision is looked up.
func TestOpenFromListingSkipsTree(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	trees := &countingTree{Git: m.git}
	m.git = trees
	m = switchTo(m, tabCode)

	before := trees.n.Load()
	if m = openPath(t, m, "kept.txt"); trees.n.Load() != before {
		t.Errorf("opening from the listing listed %d directories", trees.n.Load()-before)
	}
	if m = jumpToTag(t, m); m.file.path != "kept.txt" || !m.fileLoaded() || trees.n.Load() == before {
		t.Errorf("restoring at the tag: file %q loaded %v, listings %d; want it looked up",
			m.file.path, m.fileLoaded(), trees.n.Load()-before)
	}
}

// TestViewFillsScreen checks the screen is exactly its height in every state,
// including a description that wraps differently after a resize, so the
// content area is measured right.
func TestViewFillsScreen(t *testing.T) {
	desc := strings.Repeat("a description long enough to wrap over several lines ", 6)
	m := newModel(t, builder(git_util.LongHistory), metadata.Repo{Name: "long", Path: "repo", Description: desc})
	check := func(state string, m Model) {
		t.Helper()
		if lines := strings.Split(m.View(), "\n"); len(lines) != m.height {
			t.Errorf("%s at %dx%d: %d lines, want %d", state, m.width, m.height, len(lines), m.height)
		}
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 100, Height: 30}, {Width: 60, Height: 24}, {Width: 140, Height: 40}} {
		m = drive.Run(m.Update(size))
		check("README", m)
		check("History", switchTo(m, tabHistory))
		check("History, a body expanded", drive.Press(switchTo(m, tabHistory), "j"))
		check("Code", switchTo(m, tabCode))
		check("file", openPath(t, m, "CHANGELOG.md"))
		check("picker", drive.Press(m, "b"))
		check("picker, hash box", drive.Press(m, "b", ":"))
	}
}

// TestRowsInViewMatchFullList moves each list's cursor from end to end and
// checks the rows rendered in view are the full list, rendered whole, cut at
// the scroll offset.
func TestRowsInViewMatchFullList(t *testing.T) {
	t.Run("History", func(t *testing.T) {
		m := newModel(t, builder(git_util.DetailedMessages), metadata.Repo{Name: "d", Path: "repo"})
		m = switchTo(m, tabHistory)
		m.SetSize(100, 14) // a short window, so the list scrolls
		for range 2 * len(m.commits) {
			var full []string
			for i, c := range m.commits {
				full = append(full, m.commitRow(c, i == m.histCursor))
				if i == m.histCursor {
					full = append(full, m.activeBody()...)
				}
			}
			h := m.historyListHeight()
			if got, want := m.historyWindow(m.histScroll, h), window(full, m.histScroll, h); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("cursor %d scroll %d:\ngot\n%s\nwant\n%s", m.histCursor, m.histScroll, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			key := "j"
			if m.histCursor == len(m.commits)-1 {
				key = "k"
			}
			m = drive.Press(m, key)
		}
	})

	t.Run("picker", func(t *testing.T) {
		m := newModel(t, func(fs billy.Filesystem) error {
			b := git_util.NewBareRepo(fs, "repo").Write("f", "x\n").Commit("one")
			for i := range 30 {
				b.Tag(fmt.Sprintf("v%02d", i))
			}
			return b.Err()
		}, metadata.Repo{Name: "tags", Path: "repo"})
		m = drive.Press(m, "b")
		rows, _ := m.picker.rows()
		for range len(m.picker.refs) {
			m = drive.Press(m, "j")
			var full []string
			for _, r := range rows {
				full = append(full, m.picker.renderRow(m.styles, r))
			}
			h := min(m.pickerListHeight(), len(full))
			if got, want := m.pickerRefLines(), window(full, m.pickerScroll, h); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("cursor %d scroll %d:\ngot\n%s\nwant\n%s", m.picker.cursor, m.pickerScroll, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			if !strings.Contains(plainView(m), "> "+m.picker.refs[m.picker.cursor].Name) {
				t.Fatalf("cursor row %s not in view", m.picker.refs[m.picker.cursor].Name)
			}
		}
	})

	t.Run("Code", func(t *testing.T) {
		m := newModel(t, func(fs billy.Filesystem) error {
			b := git_util.NewBareRepo(fs, "repo")
			for i := range 40 {
				b.Write(fmt.Sprintf("f%02d.txt", i), "x\n")
			}
			return b.Commit("many").Err()
		}, metadata.Repo{Name: "many", Path: "repo"})
		m = switchTo(m, tabCode)
		for range len(m.codeEntries) {
			m = drive.Press(m, "j")
			if !strings.Contains(plainView(m), "> "+m.codeEntries[m.codeCursor].Name) {
				t.Fatalf("cursor row %d not in view:\n%s", m.codeCursor, plainView(m))
			}
			first := m.entryRow(m.codeEntries[m.codeScroll], m.codeScroll == m.codeCursor)
			if !strings.Contains(m.View(), first) {
				t.Fatalf("scroll %d: the first row in view is not entry %d", m.codeScroll, m.codeScroll)
			}
		}
	})
}

// TestExpandTabs checks tabs stop every tabWidth display cells, counting
// wide characters as two.
func TestExpandTabs(t *testing.T) {
	cases := map[string]string{
		"no tabs":  "no tabs",
		"\tx":      "    x",
		"ab\tx":    "ab  x",
		"abcd\tx":  "abcd    x",
		"a\tb\tc":  "a   b   c",
		"한\tx":     "한  x", // two cells wide
		"\t\t":     "        ",
		"x\t":      "x   ",
		"日本\t語\tx": "日本    語  x",
	}
	for in, want := range cases {
		if got := expandTabs(in); got != want {
			t.Errorf("expandTabs(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestRendersConcurrently runs Markdown renders and highlights side by side,
// as overlapping commands do; run with -race.
func TestRendersConcurrently(t *testing.T) {
	var cmds []tea.Cmd
	for i := range 4 {
		cmds = append(cmds, renderMarkdownCmd(renderKey{id: "x", width: 40 + i, dark: i%2 == 0}, "# Title\n\n```go\nfunc main() {}\n```\n"))
	}
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	for range 4 {
		cmds = append(cmds, m.highlightCmd())
		m.highlightStop = nil // keep each running
	}
	var wg sync.WaitGroup
	for _, c := range cmds {
		wg.Go(func() {
			switch msg := c().(type) {
			case markdownRenderedMsg:
				if msg.err != nil || !strings.Contains(ansi.Strip(msg.out), "func main") {
					t.Errorf("render: %v %q", msg.err, msg.out)
				}
			case fileHighlightedMsg:
				if msg.err != nil || len(msg.lines) == 0 {
					t.Errorf("highlight: %v", msg.err)
				}
			}
		})
	}
	wg.Wait()
}
