// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package history_test

import (
	"context"
	"errors"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/scaling"
)

// styles tell the page indicator's arrows apart; the rest are plain.
var styles = history.Styles{
	Page: widget.PageStyles{
		Active:   lipgloss.NewStyle().Foreground(palette.Bright),
		Disabled: lipgloss.NewStyle().Foreground(palette.Subtle),
	},
}

// repo builds a fixture and opens it, with its history newest first.
func repo(t testing.TB, build func(billy.Filesystem, string) *git_util.Builder) (*git.Repository, []git.Commit) {
	t.Helper()
	fs := memfs.New()
	b := build(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	return r, log(t, r, "HEAD")
}

// log is rev's history, newest first.
func log(t testing.TB, r *git.Repository, rev string) []git.Commit {
	t.Helper()
	walk, err := r.Log(context.Background(), rev)
	if err != nil {
		t.Fatal(err)
	}
	defer walk.Close()
	commits, err := walk.Next(context.Background(), 1000)
	if err != nil {
		t.Fatal(err)
	}
	return commits
}

// host stands in for the screen: it keeps what the tab asks of it.
type host struct {
	m     history.Model
	r     *git.Repository
	asked []tea.Msg
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	switch msg.(type) {
	case history.OpenMsg, history.DiffMsg:
		h.asked = append(h.asked, msg)
		return h, nil
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(msg)
	return h, cmd
}

// last is the last thing the tab asked of the screen, or nil.
func (h host) last() tea.Msg {
	if len(h.asked) == 0 {
		return nil
	}
	return h.asked[len(h.asked)-1]
}

// at loads rev's history and lets it arrive.
func (h host) at(rev string) host {
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(h.r, rev)
	return drive.Run(h, cmd)
}

// show is a 100×20 tab on a fixture's HEAD, with pages of size commits (0 =
// the default).
func show(t *testing.T, build func(billy.Filesystem, string) *git_util.Builder, size int) (host, []git.Commit) {
	t.Helper()
	r, commits := repo(t, build)
	m := history.New(t.Context(), styles).SetSize(100, 20)
	if size > 0 {
		m = m.WithPageSize(size)
	}
	return host{m: m, r: r}.at(commits[0].Hash), commits
}

// lines is the tab as text, without the lines' trailing blanks.
func lines(h host) []string {
	out := strings.Split(ansi.Strip(h.m.View()), "\n")
	for i, l := range out {
		out[i] = strings.TrimRight(l, " ")
	}
	return out
}

func view(h host) string { return strings.Join(lines(h), "\n") }

// cursorOn is the subject on the cursor's row.
func cursorOn(h host) string {
	for _, l := range lines(h) {
		if strings.HasPrefix(l, "> ") {
			return l
		}
	}
	return ""
}

// TestLists checks every commit is listed, newest first, the cursor on the
// newest, each row ending with its date at the right edge, and the view
// exactly as tall as the height set.
func TestLists(t *testing.T) {
	h, commits := show(t, git_util.LinearHistory, 0)
	v := view(h)
	last := -1
	for _, c := range commits {
		i := strings.Index(v, git.ShortHash(c.Hash)+" "+c.Subject)
		if i < last {
			t.Errorf("%q missing or out of order:\n%s", c.Subject, v)
		}
		last = i
	}
	if !strings.HasPrefix(cursorOn(h), "> "+git.ShortHash(commits[0].Hash)) {
		t.Errorf("cursor on %q, want the newest", cursorOn(h))
	}
	c := commits[2]
	date := c.Committer.When.Format(text.DateLayout)
	for _, row := range lines(h) {
		if !strings.Contains(row, c.Subject) {
			continue
		}
		if !strings.HasSuffix(row, date) || ansi.StringWidth(row) != 100 || strings.Index(row, c.Subject) > strings.Index(row, date) {
			t.Errorf("row %q (width %d) does not end with %s at column 100", row, ansi.StringWidth(row), date)
		}
	}
	if n := len(lines(h)); n != 20 {
		t.Errorf("%d lines, want 20", n)
	}
	if h.m.MultiPage() || slices.ContainsFunc(h.m.Hints(), func(b keyhint.Binding) bool { return b.Desc == "page" }) {
		t.Error("a one-page history offers paging")
	}
}

// TestNotes checks what the tab shows while loading, for an empty page and
// for a failed one.
func TestNotes(t *testing.T) {
	r, commits := repo(t, git_util.LinearHistory)
	h := host{m: history.New(t.Context(), styles).SetSize(100, 20), r: r}
	if !strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("before loading:\n%s", view(h))
	}
	if _, cmd := h.m.Load(r, ""); cmd != nil {
		t.Error("loaded without a revision")
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a second load started while the first runs")
	}
	if h = drive.Run(h, cmd); strings.Contains(view(h), "Loading…") {
		t.Errorf("after loading:\n%s", view(h))
	}
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a shown history was loaded again")
	}

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h = host{m: history.New(ctx, styles).SetSize(100, 20), r: r}.at(commits[0].Hash)
	if want := "Failed to load history:\n" + context.Canceled.Error(); !strings.HasPrefix(view(h), want) {
		t.Errorf("in a cancelled context:\n%s", view(h))
	}
	if h = drive.Press(h, "enter", "d"); h.last() != nil {
		t.Errorf("a failed page asked %+v", h.asked)
	}
}

// TestEmpty checks a page past the end of the history says there are no
// commits.
func TestEmpty(t *testing.T) {
	r, commits := repo(t, git_util.LinearHistory)
	h := host{m: history.New(t.Context(), styles).Resume(history.Place{Page: 9}), r: r}.at(commits[0].Hash)
	if !strings.HasPrefix(view(h), "(no commits)") {
		t.Errorf("past the end:\n%s", view(h))
	}
}

// TestExpandsActiveBody checks the body of the commit under the cursor is
// shown whole under its row, and a collapsed commit with a body is marked.
func TestExpandsActiveBody(t *testing.T) {
	h, _ := show(t, git_util.DetailedMessages, 0)
	// The newest commit has a multi-paragraph body.
	if v := view(h); !strings.Contains(v, "Configuration will grow into flags") || !strings.Contains(v, "only reserves the shape") {
		t.Errorf("active commit's body not shown whole:\n%s", v)
	}
	h = drive.Press(h, "j")
	if v := view(h); strings.Contains(v, "Configuration will grow into flags") || !strings.Contains(v, "…") {
		t.Errorf("moved off: the body is still shown, or the collapsed commit is not marked:\n%s", v)
	}
	if h = drive.Press(h, "k", "k"); !strings.Contains(view(h), "Configuration will grow into flags") {
		t.Error("k past the top moved the cursor off the newest commit")
	}
	// The body starts where the subject does.
	row, body := cursorOn(h), lineWith(h, "Configuration will grow into flags")
	subjectAt := strings.Index(row, git.ShortHash(row[2:9])) + 8
	if bodyAt := len(body) - len(strings.TrimLeft(body, " ")); bodyAt != subjectAt {
		t.Errorf("the body starts at column %d, the subject at %d:\n%s\n%s", bodyAt, subjectAt, row, body)
	}
}

// lineWith is the line of the tab that holds s.
func lineWith(h host, s string) string {
	for _, l := range lines(h) {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

// TestLongBody checks a commit with a body of a megabyte is browsed in
// time growing with it no faster than it, its body cut and said to be.
func TestLongBody(t *testing.T) {
	const reps = (1 << 20) / 56
	hosts := map[int]host{}
	for _, n := range []int{reps / 8, reps} {
		body := strings.Repeat("a long paragraph of the message, wrapped at the width. ", n)
		hosts[n], _ = show(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
			return git_util.NewBareRepo(fs, rel).Write("a", "1").Commit("first").Write("a", "2").Commit("long\n\n" + body)
		}, 0)
	}
	browse := func(h host) host {
		for range 10 {
			h = drive.Press(h, "j", "k")
			_ = view(h)
		}
		return h
	}
	scaling.Linear(t, reps/8, func(n int) { browse(hosts[n]) })
	h := browse(hosts[reps])
	if v := view(h); !strings.Contains(v, "a long paragraph") {
		t.Errorf("the body is not shown:\n%s", v)
	}
	h.m = h.m.SetSize(100, 20000)
	if v := view(h); !strings.Contains(v, "(cut: ") {
		t.Errorf("the cut is not said")
	}
}

// TestKeepsBodyInView checks the cursor's row and its body scroll into view
// on a short screen, by as little as needed.
func TestKeepsBodyInView(t *testing.T) {
	h, _ := show(t, git_util.DetailedMessages, 0)
	h.m = h.m.SetSize(100, 4)
	// Commits: config struct (body), startup line, server entry point
	// (body), initial commit. Move to the third.
	h = drive.Press(h, "j", "j")
	if v := view(h); !strings.Contains(v, "add the server entry point") || !strings.Contains(v, "This is where the process starts") {
		t.Errorf("the cursor's row or its body is out of view:\n%s", v)
	}
	if h = drive.Press(h, "k"); !strings.Contains(view(h), "log a startup line") {
		t.Errorf("cursor row out of view after moving up:\n%s", view(h))
	}

	// Shrinking the screen keeps the cursor's row in view.
	h = drive.Press(h, "j", "j")
	h.m = h.m.SetSize(100, 20)
	h.m = h.m.SetSize(100, 2)
	if !strings.Contains(cursorOn(h), "initial commit") {
		t.Errorf("after shrinking, the cursor's row is out of view:\n%s", view(h))
	}
}

// TestWindowMatchesFullList moves the cursor from end to end on a short
// screen and checks the lines in view are the whole list, as a screen tall
// enough to hold it shows it, cut at some offset.
func TestWindowMatchesFullList(t *testing.T) {
	short, commits := show(t, git_util.DetailedMessages, 0)
	short.m = short.m.SetSize(100, 5)
	tall := short
	tall.m = tall.m.SetSize(100, 100)
	for i := range 2 * len(commits) {
		key := "j"
		if i >= len(commits)-1 {
			key = "k"
		}
		full := strings.Join(lines(tall), "\n")
		got := strings.Join(lines(short), "\n")
		if !strings.Contains(full, got) || !strings.Contains(got, cursorOn(tall)) {
			t.Fatalf("step %d: the window is not a cut of the whole list with the cursor in it:\n%s\n--- whole:\n%s", i, got, full)
		}
		short, tall = drive.Press(short, key), drive.Press(tall, key)
	}
}

// TestPages checks l/h (and the arrows) page forward and back, not past
// either end, with an indicator under the list.
func TestPages(t *testing.T) {
	h, commits := show(t, git_util.LinearHistory, 2)
	if v := view(h); !strings.Contains(v, commits[1].Subject) || strings.Contains(v, commits[2].Subject) || !h.m.MultiPage() {
		t.Fatalf("page 1:\n%s", v)
	}
	if !slices.ContainsFunc(h.m.Hints(), func(b keyhint.Binding) bool { return b.Desc == "page" }) {
		t.Errorf("hints = %+v, want paging", h.m.Hints())
	}
	for _, c := range []struct {
		key  string
		page int
		has  string
	}{
		{"l", 1, commits[2].Subject}, {"right", 1, commits[3].Subject}, {"h", 0, commits[0].Subject},
		{"left", 0, commits[0].Subject}, {"right", 1, commits[2].Subject},
	} {
		h = drive.Press(h, c.key)
		if p := h.m.Place().Page; p != c.page || !strings.Contains(view(h), c.has) {
			t.Errorf("%s: page %d, want %d with %q:\n%s", c.key, p, c.page, c.has, view(h))
		}
	}
	if !strings.Contains(view(h), "p.2") {
		t.Errorf("page indicator missing:\n%s", view(h))
	}
}

// TestPageIndicator checks the "< p.N >" line below a multi-page history:
// the last line, a blank line above it, and each arrow lit only when there
// is a page that way.
func TestPageIndicator(t *testing.T) {
	h, _ := show(t, git_util.LongHistory, 0)
	on, off := styles.Page.Active, styles.Page.Disabled
	for _, step := range []struct {
		page        string
		left, right lipgloss.Style
	}{
		{"< p.1 >", off, on},
		{"< p.2 >", on, on},
		{"< p.3 >", on, off},
	} {
		plain := lines(h)
		raw := strings.Split(h.m.View(), "\n")
		n := len(plain)
		if n != 20 || strings.TrimSpace(plain[n-1]) != step.page || plain[n-2] != "" {
			t.Fatalf("want %q under a blank line, last of 20:\n%s", step.page, view(h))
		}
		if !strings.HasPrefix(raw[n-1], step.left.Render("<")) || !strings.Contains(raw[n-1], step.right.Render(">")) {
			t.Errorf("%s: arrows styled wrong: %q", step.page, raw[n-1])
		}
		h = drive.Press(h, "l")
	}
}

// TestStalePages pages forward and back before either page has arrived: in
// whichever order the replies come, the page asked for last is shown.
func TestStalePages(t *testing.T) {
	for _, order := range drive.Orders(2) {
		h, commits := show(t, git_util.LinearHistory, 1)
		h = drive.Press(h, "l")
		held := drive.Hold(h, nil)
		held.Press("l", "h") // to page 3, then back to page 1 before page 3 arrived
		if held.Len() != 2 {
			t.Fatalf("%d pages loading, want 2", held.Len())
		}
		held.Deliver(order...)
		if got := held.Settle(); got.m.Place() != (history.Place{Page: 0, Commit: commits[0].Hash}) {
			t.Errorf("replies in order %v: %+v; want the first page", order, got.m.Place())
		}
	}
}

// TestAsksTheScreen checks enter and space ask to open the commit under the
// cursor, unless it is the one shown, and d for its diff.
func TestAsksTheScreen(t *testing.T) {
	h, commits := show(t, git_util.LinearHistory, 0)
	for _, k := range []string{"enter", "space"} {
		if got := drive.Press(h, k).last(); got != nil {
			t.Errorf("%s on the commit shown asked %+v", k, got)
		}
	}
	if got := drive.Press(h, "d").last(); got != (history.DiffMsg{Commit: commits[0].Hash}) {
		t.Errorf("d asked %+v", got)
	}
	h = drive.Press(h, "j")
	for _, k := range []string{"enter", "space"} {
		if got := drive.Press(h, k).last(); got != (history.OpenMsg{Commit: commits[1].Hash}) {
			t.Errorf("%s asked %+v, want the second commit", k, got)
		}
	}
	if got := drive.Press(h, "d").last(); got != (history.DiffMsg{Commit: commits[1].Hash}) {
		t.Errorf("d asked %+v, want the second commit", got)
	}
}

// TestResume checks the tab comes back where it was left: the page loaded
// and the cursor on the commit, once, while Reset forgets it.
func TestResume(t *testing.T) {
	h, commits := show(t, git_util.LinearHistory, 2)
	h = drive.Press(h, "l", "j")
	place := h.m.Place()
	if place != (history.Place{Page: 1, Commit: commits[3].Hash}) {
		t.Fatalf("Place = %+v", place)
	}

	other := log(t, h.r, commits[1].Hash)[0].Hash
	h = h.at(other)
	if h.m.Place() != (history.Place{Commit: other}) {
		t.Errorf("another revision: %+v, want its first page", h.m.Place())
	}
	h.m = h.m.Reset().Resume(place)
	if h = h.at(commits[0].Hash); h.m.Place() != place {
		t.Errorf("resumed at %+v, want %+v", h.m.Place(), place)
	}
	// The place is used once: the next revision starts at the top.
	if h = h.at(other); h.m.Place() != (history.Place{Commit: other}) {
		t.Errorf("the revision after the resumed one: %+v, want its first page", h.m.Place())
	}

	h.m = h.m.Reset().Resume(place).Reset()
	if h = h.at(other); h.m.Place() != (history.Place{Commit: other}) {
		t.Errorf("after Reset: %+v, want the first page", h.m.Place())
	}
}

// TestResetDropsLoad checks a page asked for before Reset is dropped, and
// the revision is shown as loading until it is asked for again.
func TestResetDropsLoad(t *testing.T) {
	h, commits := show(t, git_util.LinearHistory, 0)
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(h.r, commits[1].Hash)
	late := drive.Replies(cmd)
	h.m = h.m.Reset()
	for _, msg := range late {
		h = drive.Send(h, msg)
	}
	if !strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("a dropped load was shown:\n%s", view(h))
	}
	// The revision shown before is still at hand, without reading again.
	if h.m, cmd = h.m.Load(h.r, commits[0].Hash); cmd != nil || strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("the revision shown was read again (%v), or is not shown:\n%s", cmd != nil, view(h))
	}
}

// failingLog fails every walk.
type failingLog struct{ *git.Repository }

func (failingLog) Log(context.Context, string) (*git.LogIter, error) {
	return nil, errors.New("pack missing")
}

// TestFailed checks a history that cannot be read says why.
func TestFailed(t *testing.T) {
	r, commits := repo(t, git_util.LinearHistory)
	m := history.New(t.Context(), styles).SetSize(100, 20)
	m, cmd := m.Load(failingLog{r}, commits[0].Hash)
	m, _ = m.Update(cmd())
	if v := ansi.Strip(m.View()); !strings.HasPrefix(v, "Failed to load history:\npack missing") {
		t.Errorf("view:\n%s", v)
	}
}

// TestClose checks closing stops the walk: a page asked for after it reads
// through a new one.
func TestClose(t *testing.T) {
	h, _ := show(t, git_util.LinearHistory, 1)
	h.m = h.m.Close()
	if h = drive.Press(h, "l"); h.m.Place().Page != 1 {
		t.Errorf("paging after Close: %+v", h.m.Place())
	}
}
