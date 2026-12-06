// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"fmt"
	"image/color"
	"strings"
	"sync/atomic"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/readme"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// readmes has a README in its first commit, none in the second, and
// another in the third, its tip. first and second are the first two
// commits.
func readmes(first, second *string) fixture {
	return func(fs billy.Filesystem) error {
		b := git_util.NewBareRepo(fs, "repo").Write("README.md", "# first readme\n").Write("a.txt", "a\n").Commit("first")
		*first = b.Head().String()
		b.Remove("README.md").Commit("no readme")
		*second = b.Head().String()
		return b.Write("README.md", "# third readme\n").Commit("third").Err()
	}
}

// TestReadmeFollowsRevision moves between revisions and checks the README
// shown is the pinned revision's, and the tab is left for Code on one
// without a README.
func TestReadmeFollowsRevision(t *testing.T) {
	var first, second string
	m := newModel(t, readmes(&first, &second), metadata.Repo{Name: "readmes", Path: "repo"})
	if !strings.Contains(plainView(m), "third readme") {
		t.Fatalf("the tip's README is not shown:\n%s", plainView(m))
	}
	if m = typeHash(m, first[:8]); m.tab != tabReadme || !strings.Contains(plainView(m), "first readme") {
		t.Errorf("at the first commit:\n%s", plainView(m))
	}
	if m = drive.Press(m, "esc"); !strings.Contains(plainView(m), "third readme") {
		t.Errorf("back at the tip:\n%s", plainView(m))
	}
	if m = typeHash(m, second[:8]); m.tab != tabCode || m.showReadme() {
		t.Errorf("without a README: tab %d, README offered %v", m.tab, m.showReadme())
	}
	// From the Code tab too, which does not show the README.
	m = drive.Press(m, "esc")
	if m = typeHash(switchTo(m, tabCode), second[:8]); m.showReadme() {
		t.Error("without a README, from the Code tab: README offered")
	}
}

// TestReadmeOfferedWhileResolving checks the README tab is offered while
// a branch resolves, even when the revision left had no README.
func TestReadmeOfferedWhileResolving(t *testing.T) {
	var first, second string
	m := newModel(t, readmes(&first, &second), metadata.Repo{Name: "readmes", Path: "repo"})
	m = typeHash(m, second[:8])
	m, cmd := pickWhere(t, drive.Press(m, "b"), isBranch).Update(drive.Key("enter"))
	picked := drive.Replies(cmd) // the pick, not the resolution it starts
	if len(picked) != 1 {
		t.Fatalf("enter in the picker yielded %v", picked)
	}
	if m, _ = m.Update(picked[0]); m.rev != "" || !m.showReadme() {
		t.Errorf("resolving %q: README offered %v", m.rev, m.showReadme())
	}
}

// TestStaleReadmeAbsence checks that a revision's lack of a README, told
// after another revision is pinned, does not move that one off its README.
func TestStaleReadmeAbsence(t *testing.T) {
	var first, second string
	m := newModel(t, readmes(&first, &second), metadata.Repo{Name: "readmes", Path: "repo"})
	m = typeHash(m, first[:8])
	for _, r := range "b:" + second[:8] {
		m = drive.Press(m, string(r))
	}
	m, cmd := m.Update(drive.Key("enter"))
	var absent []tea.Msg
	for queue := drive.Replies(cmd); len(queue) > 0; queue = queue[1:] {
		if _, ok := queue[0].(readme.AbsentMsg); ok {
			absent = append(absent, queue[0])
			continue
		}
		var next tea.Cmd
		m, next = m.Update(queue[0])
		queue = append(queue, drive.Replies(next)...)
	}
	if len(absent) != 1 || m.showReadme() {
		t.Fatalf("at the second commit: told %v, README offered %v", absent, m.showReadme())
	}
	m = drive.Press(m, "esc") // back to the first commit, on its README
	if m = drive.Send(m, absent[0]); m.tab != tabReadme || !strings.Contains(plainView(m), "first readme") {
		t.Errorf("the second commit's absence moved the first off its README: tab %d\n%s", m.tab, plainView(m))
	}
}

// TestReadmeFollowsScreen checks the README is rendered at the screen's
// width, kept in place while it re-renders after a resize, and scrolled by
// keys.
func TestReadmeFollowsScreen(t *testing.T) {
	var long strings.Builder
	long.WriteString("# long\n\n" + strings.Repeat("word ", 60) + "\n\n")
	for i := range 200 {
		fmt.Fprintf(&long, "paragraph %d\n\n", i)
	}
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.NewBareRepo(fs, "repo").Write("README.md", long.String()).Commit("docs").Err()
	}, metadata.Repo{Name: "long", Path: "repo"})
	if widest(m.readme.View()) <= 60 {
		t.Fatalf("at 100 columns the README is at most 60 wide:\n%s", plainView(m))
	}
	m = drive.Press(m, "j", "j", "j", "j", "j", "j", "j", "j", "j", "j")
	if strings.Contains(plainView(m), "word") {
		t.Fatalf("the README did not scroll:\n%s", plainView(m))
	}
	m, cmd := m.Update(tea.WindowSizeMsg{Width: 60, Height: 30})
	if !strings.Contains(plainView(m), "paragraph") {
		t.Errorf("the README was not kept on screen while it re-renders:\n%s", plainView(m))
	}
	if m = drive.Run(m, cmd); strings.Contains(plainView(m), "word") {
		t.Errorf("the resize scrolled back to the top:\n%s", plainView(m))
	}
	for range 30 {
		m = drive.Press(m, "k")
	}
	if !strings.Contains(plainView(m), "word") || widest(m.readme.View()) > 60 {
		t.Errorf("not at 60 columns:\n%s", plainView(m))
	}
}

// widest is the width of the widest line of s.
func widest(s string) int {
	w := 0
	for _, l := range strings.Split(s, "\n") {
		w = max(w, ansi.StringWidth(strings.TrimRight(ansi.Strip(l), " ")))
	}
	return w
}

// TestBackgroundChangeRestyles checks a newly reported background re-renders
// the README in the matching style.
func TestBackgroundChangeRestyles(t *testing.T) {
	m := newFileTreeModel(t)
	dark := m.readme.View()
	m, cmd := m.Update(tea.BackgroundColorMsg{Color: color.White})
	if m = drive.Run(m, cmd); m.readme.View() == dark || ansi.Strip(m.readme.View()) != ansi.Strip(dark) {
		t.Error("README not re-rendered for a light background, or with other text")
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
			var first, second string
			m := newModelIn(t, session, readmes(&first, &second), metadata.Repo{Name: "readmes", Path: "repo"})
			var load tea.Cmd
			m.readme, load = m.readme.Load(m.git, first)

			end(&m, endSession)
			if m.readme, _ = m.readme.Update(load()); !strings.Contains(ansi.Strip(m.readme.View()), context.Canceled.Error()) {
				t.Errorf("the README load did not give up:\n%s", ansi.Strip(m.readme.View()))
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
	for _, size := range []tea.WindowSizeMsg{{Width: 100, Height: 30}, {Width: 60, Height: 24}, {Width: 140, Height: 40}, {Width: 30, Height: 40}} {
		m = drive.Run(m.Update(size))
		check("README", m)
		check("History", switchTo(m, tabHistory))
		check("History, a body expanded", drive.Press(switchTo(m, tabHistory), "j"))
		check("History, help expanded", drive.Press(switchTo(m, tabHistory), "?"))
		check("Code", switchTo(m, tabCode))
		check("file", openPath(t, m, "CHANGELOG.md"))
		check("file, help expanded", drive.Press(openPath(t, m, "CHANGELOG.md"), "?"))
		check("diff", drive.Press(switchTo(m, tabHistory), "d"))
		check("diff of a file", drive.Press(switchTo(m, tabHistory), "d", "enter"))
		check("diff of a file, help expanded", drive.Press(switchTo(m, tabHistory), "d", "enter", "?"))
		check("picker", drive.Press(m, "b"))
		check("picker, hash box", drive.Press(m, "b", ":"))
	}
}
