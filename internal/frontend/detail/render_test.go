// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"fmt"
	"image/color"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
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

	stale := cmd().(readmeRenderedMsg)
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
	if m = jumpToTag(t, m); m.file.Path() != "kept.txt" || fileTop(m) != "1 │ one" || trees.n.Load() == before {
		t.Errorf("restoring at the tag: file %q at %q, listings %d; want it looked up",
			m.file.Path(), fileTop(m), trees.n.Load()-before)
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
			if got, want := m.historyWindow(m.histScroll, h), text.Window(full, m.histScroll, h); strings.Join(got, "\n") != strings.Join(want, "\n") {
				t.Fatalf("cursor %d scroll %d:\ngot\n%s\nwant\n%s", m.histCursor, m.histScroll, strings.Join(got, "\n"), strings.Join(want, "\n"))
			}
			key := "j"
			if m.histCursor == len(m.commits)-1 {
				key = "k"
			}
			m = drive.Press(m, key)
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
