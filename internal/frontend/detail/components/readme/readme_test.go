// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package readme_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/readme"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// sizes are the screen's limits, the configuration's defaults.
var sizes = limits.Limits{
	FileSize:   git_util.FileSize,
	RenderSize: git_util.RenderSize,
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
	commits, err := walk.Next(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	return r, commits
}

// host stands in for the screen: it keeps what the tab tells it, and lets
// the tab work after every update.
type host struct {
	m      readme.Model
	r      browse.Reader
	absent []readme.AbsentMsg
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	if msg, ok := msg.(readme.AbsentMsg); ok {
		h.absent = append(h.absent, msg)
		return h, nil
	}
	var cmd, work tea.Cmd
	h.m, cmd = h.m.Update(msg)
	h.m, work = h.m.Work()
	return h, tea.Batch(cmd, work)
}

// at reads the README of rev and lets it arrive and render.
func (h host) at(rev string) host {
	var cmd tea.Cmd
	h.m, cmd = h.m.Reset().Load(h.r, rev)
	return drive.Run(h, cmd)
}

// newHost is a 100×20 tab on r, dark, with its loads in ctx.
func newHost(ctx context.Context, r browse.Reader) host {
	return host{m: readme.New(ctx, readme.Styles{}, sizes).SetDark(true).SetSize(100, 20), r: r}
}

// show is the tab on a fixture at rev.
func show(t *testing.T, r browse.Reader, rev string) host {
	t.Helper()
	return newHost(t.Context(), r).at(rev)
}

// view is the tab as text, without the lines' trailing blanks.
func view(h host) string {
	lines := strings.Split(ansi.Strip(h.m.View()), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// withReadme is a one-commit repository whose README.md is s.
func withReadme(s string) func(billy.Filesystem, string) *git_util.Builder {
	return func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("README.md", s).Commit("docs")
	}
}

// long is a README of 200 paragraphs.
func long() string {
	var b strings.Builder
	b.WriteString("# long\n\n")
	for i := range 200 {
		fmt.Fprintf(&b, "paragraph %d\n\n", i)
	}
	return b.String()
}

// TestRenders checks the README is shown rendered, exactly as tall as the
// height set, and that a revision with one is not absent.
func TestRenders(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := show(t, r, commits[0].Hash)
	if v := view(h); !strings.Contains(v, "tree fixture") || strings.Contains(v, "# ") || len(strings.Split(v, "\n")) != 20 {
		t.Errorf("not rendered, or not 20 lines:\n%s", v)
	}
	if h.m.Absent() || len(h.absent) != 0 {
		t.Error("a README that exists is absent")
	}
}

// TestLoading checks the tab says so until the README is read, reads it
// once, and that one read already is not read again.
func TestLoading(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := newHost(t.Context(), r)
	if h.m.Absent() {
		t.Error("a new tab is absent")
	}
	if _, cmd := h.m.Load(r, ""); cmd != nil || view(h) != "Loading…"+strings.Repeat("\n", 19) {
		t.Errorf("without a revision: loaded %v:\n%s", cmd != nil, view(h))
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a second read started while the first runs")
	}
	if h.m.Absent() {
		t.Error("absent before it was read")
	}
	h = drive.Run(h, cmd)
	if _, again := h.m.Reset().Load(r, commits[0].Hash); again != nil {
		t.Error("the README read already was read again")
	}
}

// TestRendersInBackground checks the README waits for its rendering, with a
// note until it arrives, and that one rendering is started at a time.
func TestRendersInBackground(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := newHost(t.Context(), r)
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	h.m, _ = h.m.Update(cmd()) // read, not rendered
	if !strings.HasPrefix(view(h), "Rendering…") {
		t.Fatalf("no note while it renders:\n%s", view(h))
	}
	h.m, cmd = h.m.Work()
	if cmd == nil {
		t.Fatal("no render started")
	}
	if _, again := h.m.Work(); again != nil {
		t.Error("a second render started while the first runs")
	}
	if h = drive.Run(h, cmd); !strings.Contains(view(h), "tree fixture") {
		t.Errorf("the rendering did not arrive:\n%s", view(h))
	}
	if _, again := h.m.Work(); again != nil {
		t.Error("rendered again with nothing changed")
	}
}

// TestDropsStaleRenders checks a rendering for another width, another
// background or another revision is dropped.
func TestDropsStaleRenders(t *testing.T) {
	r, commits := repo(t, moving)
	h := show(t, r, commits[1].Hash)
	shown := h.m.View()

	_, wide := h.m.SetSize(120, 20).Work()
	_, light := h.m.SetDark(false).Work()
	if wide == nil || light == nil {
		t.Fatal("no render for another width or background")
	}
	h.m, _ = h.m.Update(wide())
	if h.m, _ = h.m.Update(light()); h.m.View() != shown {
		t.Errorf("a rendering for another width or background was shown:\n%s", h.m.View())
	}

	// A rendering of this revision, for the next one's width, arrives
	// after the next one is read.
	_, old := h.m.SetSize(120, 20).Work()
	h.m = h.m.SetSize(120, 20)
	var load tea.Cmd
	h.m, load = h.m.Reset().Load(r, commits[0].Hash)
	h.m, _ = h.m.Update(load())
	if h.m, _ = h.m.Update(old()); !strings.HasPrefix(view(h), "Rendering…") {
		t.Errorf("the last revision's rendering was shown for the next:\n%s", view(h))
	}
}

// TestDropsUnwantedRender checks the tab's own rendering, for a width it
// has left by the time the rendering arrives, is not shown; and the
// rendering for the width it is at then starts.
func TestDropsUnwantedRender(t *testing.T) {
	r, commits := repo(t, moving)
	h := show(t, r, commits[1].Hash)
	shown := h.m.View()
	var wide tea.Cmd
	if h.m, wide = h.m.SetSize(120, 20).Work(); wide == nil {
		t.Fatal("no render for the new width")
	}
	h.m = h.m.SetSize(100, 20)
	var next tea.Cmd
	if h.m, _ = h.m.Update(wide()); h.m.View() != shown {
		t.Errorf("a rendering for a width left was shown:\n%s", h.m.View())
	}
	if h.m, next = h.m.SetSize(90, 20).Work(); next == nil {
		t.Error("no render once the one in flight was done")
	}
}

// TestRendersOneAtATime checks a resize renders at one width at a time,
// and, once it is done, at the width the tab is then, skipping those it
// passed through.
func TestRendersOneAtATime(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := show(t, r, commits[0].Hash)
	var first tea.Cmd
	h.m, first = h.m.SetSize(90, 20).Work()
	if first == nil {
		t.Fatal("no render for the new width")
	}
	for _, w := range []int{80, 70, 60} {
		var again tea.Cmd
		if h.m, again = h.m.SetSize(w, 20).Work(); again != nil {
			t.Fatalf("at %d, a render started while one runs", w)
		}
	}
	// The one at 90 is done: dropped, and 60, where the tab is, starts.
	var next tea.Cmd
	h.m, _ = h.m.Update(first())
	if h.m, next = h.m.Work(); next == nil {
		t.Fatal("no render for the width the tab is at")
	}
	h = drive.Run(h, next)
	for _, l := range strings.Split(view(h), "\n") {
		if ansi.StringWidth(l) > 60 {
			t.Fatalf("not rendered at 60:\n%s", view(h))
		}
	}
}

// TestTooLargeToRender checks a README too large to render is shown as
// its text.
func TestTooLargeToRender(t *testing.T) {
	big := "# big\n\n" + strings.Repeat("a line of *text*\n", int(git_util.RenderSize)/17+1)
	r, commits := repo(t, withReadme(big))
	v := view(show(t, r, commits[0].Hash))
	if !strings.Contains(v, "README.md is too large to render") || !strings.Contains(v, "a line of *text*") {
		t.Errorf("not shown as text:\n%.500s", v)
	}
}

// moving has two commits, whose READMEs differ.
func moving(fs billy.Filesystem, rel string) *git_util.Builder {
	return git_util.NewBareRepo(fs, rel).
		Write("README.md", "# first\n").Commit("first").
		Write("README.md", "# second\n").Commit("second")
}

// TestKeepsScrollOnRewrap scrolls a long README and checks that a resize and
// a background change re-render it without jumping back to the top, while
// the last rendering stays on screen until the new one arrives; another
// revision starts at the top.
func TestKeepsScrollOnRewrap(t *testing.T) {
	r, commits := repo(t, withReadme(long()))
	h := show(t, r, commits[0].Hash)
	top := view(h)
	for range 50 {
		h = drive.Press(h, "j")
	}
	if view(h) == top || strings.Contains(view(h), "paragraph 0\n") {
		t.Fatalf("did not scroll:\n%s", view(h))
	}

	h.m = h.m.SetSize(90, 20)
	h, cmd := h.Update(nil)
	if cmd == nil || !strings.Contains(view(h), "paragraph") {
		t.Fatalf("resize: no render, or the README left the screen:\n%s", view(h))
	}
	if h = drive.Run(h, cmd); strings.Contains(view(h), "# long") || strings.Contains(view(h), "paragraph 0\n") {
		t.Errorf("resize scrolled back to the top:\n%s", view(h))
	}

	scrolled := view(h)
	h.m = h.m.SetDark(false)
	if h = drive.Run(h.Update(nil)); ansi.Strip(h.m.View()) == "" || view(h) != scrolled {
		t.Errorf("a light background moved or changed the text:\n%s", view(h))
	}
}

// TestScrollsToTheEnd checks scrolling stops with the README's last line
// at the bottom of the tab.
func TestScrollsToTheEnd(t *testing.T) {
	r, commits := repo(t, withReadme(long()))
	h := show(t, r, commits[0].Hash)
	for range 1000 {
		h = drive.Press(h, "j")
	}
	lines := strings.Split(strings.TrimRight(view(h), "\n"), "\n")
	if len(lines) < 19 || !strings.Contains(view(h), "paragraph 199") || strings.TrimSpace(lines[0]) == "" && strings.TrimSpace(lines[1]) == "" {
		t.Errorf("past the end:\n%s", view(h))
	}
}

// TestScrollKeys checks the tab scrolls on the keys the file and diff views
// do, to the end and back, and that d, h and l, the screen's or nobody's,
// do not scroll it.
func TestScrollKeys(t *testing.T) {
	r, commits := repo(t, withReadme(long()))
	h := show(t, r, commits[0].Hash)
	top := view(h)
	for _, key := range []string{"d", "h", "l", "left", "right"} {
		if h = drive.Press(h, key); view(h) != top {
			t.Errorf("%s scrolled:\n%s", key, view(h))
		}
	}
	for _, key := range []string{"G", "end"} {
		if h = drive.Press(drive.Press(h, "g"), key); !strings.Contains(view(h), "paragraph 199") {
			t.Errorf("%s did not go to the end:\n%s", key, view(h))
		}
	}
	for _, key := range []string{"g", "home"} {
		if h = drive.Press(drive.Press(h, "G"), key); view(h) != top {
			t.Errorf("%s did not go to the top:\n%s", key, view(h))
		}
	}
	for _, keys := range [][2]string{{"j", "k"}, {"down", "up"}, {"pgdown", "pgup"}, {"ctrl+d", "ctrl+u"}} {
		h = drive.Press(h, keys[0])
		if view(h) == top {
			t.Errorf("%s did not scroll", keys[0])
		}
		if h = drive.Press(h, keys[1]); view(h) != top {
			t.Errorf("%s did not scroll back", keys[1])
		}
	}
}

// TestRestyles checks a background change re-renders in the matching
// style, with the same text.
func TestRestyles(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := show(t, r, commits[0].Hash)
	dark := h.m.View()
	h.m = h.m.SetDark(false)
	if h = drive.Run(h.Update(nil)); h.m.View() == dark || ansi.Strip(h.m.View()) != ansi.Strip(dark) {
		t.Errorf("not re-rendered for a light background, or with other text")
	}
}

// TestAbsent checks a revision without a README says so, and tells the
// screen once it is read.
func TestAbsent(t *testing.T) {
	r, commits := repo(t, git_util.MultiAuthor)
	h := show(t, r, commits[0].Hash)
	if !h.m.Absent() || !strings.HasPrefix(view(h), "This revision has no README.") {
		t.Errorf("absent %v:\n%s", h.m.Absent(), view(h))
	}
	if len(h.absent) != 1 || h.absent[0] != (readme.AbsentMsg{Rev: commits[0].Hash}) {
		t.Errorf("told the screen %+v", h.absent)
	}
	if h.m = h.m.Reset(); h.m.Absent() {
		t.Error("absent after Reset, with no revision asked for")
	}
}

// TestTooLarge checks a README over the size limit is reported by name.
func TestTooLarge(t *testing.T) {
	r, commits := repo(t, withReadme(strings.Repeat("a", int(git_util.FileSize)+1)))
	h := show(t, r, commits[0].Hash)
	if !strings.HasPrefix(view(h), "README.md is too large to display (") || h.m.Absent() {
		t.Errorf("absent %v:\n%s", h.m.Absent(), view(h))
	}
	m, load := readme.New(t.Context(), readme.Styles{}, sizes).Load(r, commits[0].Hash)
	if m, _ = m.Update(load()); m.Absent() {
		t.Fatal("absent")
	}
	if _, cmd := m.Work(); cmd != nil {
		t.Error("rendering a README that could not be read")
	}
}

// failingTree fails every listing.
type failingTree struct{ browse.Reader }

func (failingTree) Tree(context.Context, string, string) ([]git.TreeEntry, error) {
	return nil, errors.New("disk on fire")
}

// TestLoadError checks a failed read is shown.
func TestLoadError(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	if h := show(t, failingTree{r}, commits[0].Hash); !strings.HasPrefix(view(h), "Failed to load README:\ndisk on fire") {
		t.Errorf("view:\n%s", view(h))
	}
}

// TestStaleLoad checks a read asked for before another, or before Reset, is
// dropped, in whichever order the replies come.
func TestStaleLoad(t *testing.T) {
	r, commits := repo(t, moving)
	for _, order := range drive.Orders(2) {
		h := newHost(t.Context(), r)
		var first, second tea.Cmd
		h.m, first = h.m.Load(r, commits[1].Hash)
		h.m, second = h.m.Reset().Load(r, commits[0].Hash)
		replies := []tea.Msg{first(), second()}
		for _, i := range order {
			h = drive.Send(h, replies[i])
		}
		if v := view(h); !strings.Contains(v, "second") || strings.Contains(v, "first") {
			t.Errorf("replies in order %v:\n%s", order, v)
		}
	}

	h := newHost(t.Context(), r)
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	h.m = h.m.Reset()
	if h = drive.Run(h, cmd); !strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("a read from before Reset was shown:\n%s", view(h))
	}
}

// TestLoadsStopWithTheContext checks the tab's reads run in its context.
func TestLoadsStopWithTheContext(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := newHost(ctx, r).at(commits[0].Hash)
	if !strings.HasPrefix(view(h), "Failed to load README:\n"+context.Canceled.Error()) {
		t.Errorf("in a cancelled context:\n%s", view(h))
	}
}
