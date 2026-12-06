// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package diff_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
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
func repo(t *testing.T, build func(billy.Filesystem, string) *git_util.Builder) (*git.Repository, []git.Commit) {
	t.Helper()
	fs := memfs.New()
	if err := build(fs, "repo").Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	walk, err := r.Log(t.Context(), "HEAD")
	if err != nil {
		t.Fatal(err)
	}
	defer walk.Close()
	commits, err := walk.Next(t.Context(), 100)
	if err != nil {
		t.Fatal(err)
	}
	return r, commits
}

// work runs the background diffs the view asks for until it asks for none.
func work(m diff.Model) diff.Model {
	for {
		var cmd tea.Cmd
		if m, cmd = m.Work(); cmd == nil {
			return m
		}
		m = drive.Run(m, cmd)
	}
}

// press sends keys, letting the background diffs run after each.
func press(m diff.Model, keys ...string) diff.Model {
	for _, k := range keys {
		m = work(drive.Press(m, k))
	}
	return m
}

// open opens the diff of commit, 100×20, and lets it list and diff.
func open(t *testing.T, r diff.Reader, commit, focus, tipOf string) diff.Model {
	t.Helper()
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	m, cmd := m.Open(r, commit, focus, tipOf)
	return work(drive.Run(m, cmd))
}

func view(m diff.Model) string {
	return ansi.Strip(m.Bar("") + "\n" + m.View())
}

func lineWith(m diff.Model, s string) string {
	for _, l := range strings.Split(view(m), "\n") {
		if strings.Contains(l, s) {
			return strings.TrimRight(l, " ")
		}
	}
	return ""
}

func hasHint(m diff.Model, key, desc string) bool {
	for _, h := range m.Hints() {
		if h.Key == key && h.Desc == desc {
			return true
		}
	}
	return false
}

// cursorOn moves the list's cursor onto the change to p.
func cursorOn(t *testing.T, m diff.Model, p string) diff.Model {
	t.Helper()
	m = press(m, "g")
	for range 20 {
		if strings.Contains(lineWith(m, "> "), p) {
			return m
		}
		m = press(m, "j")
	}
	t.Fatalf("no change to %s:\n%s", p, view(m))
	return m
}

// TestList checks the list of changed files, git status style, with each
// file's line counts once diffed.
func TestList(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	m := open(t, r, commits[0].Hash, "", "main")
	want := "parent " + git.ShortHash(commits[1].Hash) + " → main " + git.ShortHash(commits[0].Hash)
	if bar := lineWith(m, "→"); bar != want {
		t.Errorf("bar = %q, want %q", bar, want)
	}
	for _, want := range []struct{ row, stat string }{
		{"A  added.txt", "+1"},
		{"D  gone.txt", "−1"},
		{"M  image.bin", "binary"},
		{"R  old/name.txt → new/name.txt", "+0"},
		{"M  poem.txt", "+2 −2"},
		{"M  vendor/lib", "+1 −1"},
	} {
		if l := lineWith(m, want.row); !strings.HasSuffix(l, want.stat) {
			t.Errorf("row %q = %q, want it to end in %q", want.row, l, want.stat)
		}
	}
	if !hasHint(m, "enter", "diff") || !hasHint(m, "b", "compare") || !hasHint(m, "esc/q", "close") {
		t.Errorf("hints = %+v", m.Hints())
	}

	// esc closes it.
	m, cmd := m.Update(drive.Key("esc"))
	if m.IsOpen() || cmd != nil {
		t.Error("esc did not close the diff")
	}
}

// TestRoot checks a root commit's diff is from an empty tree, named by its
// hash when it is no ref's tip.
func TestRoot(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	m := open(t, r, commits[1].Hash, "", "")
	if bar := lineWith(m, "→"); bar != "empty tree → "+git.ShortHash(commits[1].Hash) {
		t.Errorf("bar = %q", bar)
	}
}

// TestFile checks a file's diff: hunk headers, the changed lines marked and
// numbered on their side, n/N through the files and esc back to the list.
func TestFile(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	m := press(cursorOn(t, open(t, r, commits[0].Hash, "", "main"), "poem.txt"), "enter")
	v := view(m)
	for _, want := range []string{"@@ -7,7 +7,7 @@", "10    │ -line 10", "   10 │ +line 10 edited", " 9  9 │  line 9", "@@ -22,7 +22,7 @@"} {
		if !strings.Contains(v, want) {
			t.Errorf("diff lacks %q:\n%s", want, v)
		}
	}
	if bar := lineWith(m, "poem.txt  M"); !strings.HasPrefix(bar, "poem.txt  M  +2 −2  5/6") {
		t.Errorf("file line = %q, want the file, its counts and its place", bar)
	}
	if bar := lineWith(m, "→"); !strings.Contains(bar, "→ main "+git.ShortHash(commits[0].Hash)) {
		t.Errorf("bar = %q, want what is compared above the file", bar)
	}
	if !hasHint(m, "n/N", "next/prev file") || !hasHint(m, "esc/q", "files") {
		t.Errorf("hints = %+v", m.Hints())
	}

	if m = press(m, "n"); !strings.Contains(view(m), "Subproject commit "+git_util.ChangeKindsSubmoduleAfter) {
		t.Errorf("n did not show the next file:\n%s", view(m))
	}
	if m = press(m, "n"); !strings.Contains(lineWith(m, "vendor/lib  M"), "6/6") {
		t.Error("n moved past the last file")
	}
	if m = press(m, "N", "N"); !strings.Contains(view(m), "Renamed without changes.") {
		t.Errorf("N N did not reach the rename:\n%s", view(m))
	}
	if m = press(m, "N"); !strings.Contains(view(m), "Binary file not shown.") {
		t.Errorf("binary file:\n%s", view(m))
	}
	if m = press(m, "N", "N"); !strings.Contains(view(m), "+new here") {
		t.Errorf("the added file:\n%s", view(m))
	}
	if m = press(m, "esc"); !strings.Contains(view(m), "M  poem.txt") || !m.IsOpen() {
		t.Errorf("esc did not return to the list:\n%s", view(m))
	}
}

// TestWrapAndPan checks a long line pans sideways, or wraps with w.
func TestWrapAndPan(t *testing.T) {
	long := strings.Repeat("abcdefghij", 20)
	r, commits := repo(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("f.txt", "short\n").Commit("one").Write("f.txt", long+"END\n").Commit("two")
	})
	m := press(open(t, r, commits[0].Hash, "", ""), "enter")
	if strings.Contains(view(m), "END") || !hasHint(m, "←/→", "pan") {
		t.Fatalf("the long line is not cut:\n%s", view(m))
	}
	if m = press(m, strings.Split(strings.Repeat("l", 40), "")...); !strings.Contains(view(m), "END") {
		t.Errorf("panning right did not reach the end:\n%s", view(m))
	}
	if m = press(m, "w"); !strings.Contains(view(m), "END") || hasHint(m, "←/→", "pan") || !hasHint(m, "w", "no wrap") {
		t.Errorf("w did not wrap:\n%s", view(m))
	}
	// Wrapped, then narrower or wider: the line is wrapped again, whole.
	for _, width := range []int{50, 120} {
		m = m.SetSize(width, 20)
		var joined strings.Builder
		for _, l := range strings.Split(view(m), "\n") {
			if ansi.StringWidth(l) > width {
				t.Errorf("width %d: a row of %d columns: %q", width, ansi.StringWidth(l), l)
			}
			if _, after, ok := strings.Cut(l, "│ "); ok {
				joined.WriteString(strings.TrimRight(after, " "))
			}
		}
		if !strings.Contains(joined.String(), long+"END") {
			t.Errorf("width %d: the wrapped line lost text:\n%s", width, view(m))
		}
	}
}

// TestFocus checks a diff opened on a file shows it, and one opened on a
// file it did not change lists the files with a notice.
func TestFocus(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	if m := open(t, r, commits[0].Hash, "new/name.txt", ""); !strings.Contains(view(m), "Renamed without changes.") {
		t.Errorf("not opened on the renamed file:\n%s", view(m))
	}

	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	m, cmd := m.Open(r, commits[0].Hash, "nowhere.txt", "")
	var notice string
	for _, msg := range drive.Replies(cmd) {
		var next tea.Cmd
		m, next = m.Update(msg)
		for _, msg := range drive.Replies(next) {
			if n, ok := msg.(diff.NoticeMsg); ok {
				notice = n.Text
			}
		}
	}
	if notice != "nowhere.txt is not changed here." || !strings.Contains(view(m), "M  poem.txt") {
		t.Errorf("notice %q:\n%s", notice, view(m))
	}
	if bar := ansi.Strip(m.Bar("a note")); !strings.Contains(strings.Split(bar, "\n")[0], "  a note") {
		t.Errorf("the screen's notice is not on the bar: %q", bar)
	}
}

// TestCompare checks a comparison from the merge base, . for the trees
// directly, the open file kept across a change, and esc back to the
// commit's own diff with its cursor.
func TestCompare(t *testing.T) {
	r, commits := repo(t, git_util.Branched) // HEAD is feature/widget
	branches, err := r.Branches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	var main git.Ref
	for _, b := range branches {
		if b.Name != "feature/widget" {
			main = b
		}
	}
	m := open(t, r, commits[0].Hash, "", "feature/widget")

	m, cmd := m.Update(drive.Key("b"))
	if msgs := drive.Replies(cmd); len(msgs) != 1 || msgs[0] != (diff.CompareMsg{}) {
		t.Fatalf("b asked %v, want CompareMsg", msgs)
	}
	m, cmd = m.CompareWith(main)
	m = work(drive.Run(m, cmd))
	if m.Base() != main {
		t.Errorf("base %+v, want main", m.Base())
	}
	want := "merge base " + git.ShortHash(commits[1].Hash) + " of " + main.Name + " → feature/widget " + git.ShortHash(commits[0].Hash) + "  1 file"
	if bar := lineWith(m, "→"); bar != want {
		t.Errorf("bar = %q, want %q", bar, want)
	}
	if !hasHint(m, ".", "direct") || !hasHint(m, "b", "base") || !hasHint(m, "esc/q", "commit") {
		t.Errorf("hints = %+v", m.Hints())
	}

	m = press(m, ".")
	if !strings.Contains(view(m), "M  app.txt") || !strings.HasPrefix(lineWith(m, "→"), main.Name+" ") || !hasHint(m, ".", "from merge base") {
		t.Errorf("direct:\n%s", view(m))
	}

	// The open file stays open across a change of base.
	m = press(cursorOn(t, m, "widget.txt"), "enter", ".")
	if !strings.Contains(lineWith(m, "widget.txt  A"), "1/1") {
		t.Errorf("after . on a file:\n%s", view(m))
	}

	if m = press(m, "esc", "esc"); m.Base().Full != "" || !strings.Contains(view(m), "A  widget.txt") || strings.Contains(view(m), "app.txt") {
		t.Errorf("esc esc: base %+v; want the commit's own diff:\n%s", m.Base(), view(m))
	}
	if m = press(m, "esc"); m.IsOpen() {
		t.Error("third esc left the diff open")
	}
}

// TestCompareAncestor checks a base the commit descends from is compared
// from itself, with no toggle.
func TestCompareAncestor(t *testing.T) {
	r, commits := repo(t, git_util.Branched)
	m := open(t, r, commits[0].Hash, "", "feature/widget")
	m, cmd := m.CompareWith(git.CommitRef(commits[1].Hash))
	m = work(drive.Run(m, cmd))
	if bar := lineWith(m, "→"); !strings.HasPrefix(bar, git.ShortHash(commits[1].Hash)+" → feature/widget") || !strings.HasSuffix(bar, "  1 file") {
		t.Errorf("bar = %q, want the ancestor itself compared from", bar)
	}
	if hasHint(m, ".", "direct") {
		t.Error("hints offer a toggle for an ancestor")
	}
	if press(m, ".").Base() != m.Base() || strings.Contains(view(press(m, ".")), "app.txt") {
		t.Error(". toggled a comparison where both ways are the same")
	}
}

// TestListScrolls walks a list longer than the view and checks the cursor
// stays in it.
func TestListScrolls(t *testing.T) {
	r, commits := repo(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := git_util.NewBareRepo(fs, rel)
		for i := range 40 {
			b = b.Write("f"+strings.Repeat("x", i)+".txt", "x\n")
		}
		return b.Commit("many")
	})
	m := open(t, r, commits[0].Hash, "", "").SetSize(100, 5)
	for _, key := range []string{"j", "pgdown", "G", "k", "pgup", "g"} {
		for range 3 {
			m = press(m, key)
			if lineWith(m, "> ") == "" {
				t.Fatalf("after %s the cursor is out of view:\n%s", key, view(m))
			}
		}
	}
}

// slowReader is a repository whose reads wait until released, recording the
// contexts they ran in.
type slowReader struct {
	*git.Repository
	release chan struct{}
	mu      sync.Mutex
	diffed  []string
	ctxs    []context.Context
}

func (s *slowReader) FileDiff(ctx context.Context, c git.Change, maxSize int64) (git.FileDiff, error) {
	s.mu.Lock()
	s.diffed = append(s.diffed, c.Path())
	s.ctxs = append(s.ctxs, ctx)
	s.mu.Unlock()
	select {
	case <-s.release:
	case <-ctx.Done():
		return git.FileDiff{}, ctx.Err()
	}
	return s.Repository.FileDiff(ctx, c, maxSize)
}

// TestWorkOrder checks files are diffed one at a time, the open one first,
// else those on screen.
func TestWorkOrder(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	s := &slowReader{Repository: r, release: make(chan struct{})}
	close(s.release)
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	m, cmd := m.Open(s, commits[0].Hash, "poem.txt", "")
	m = drive.Run(m, cmd)
	m, first := m.Work()
	if _, again := m.Work(); again != nil {
		t.Error("a second job started while one runs")
	}
	m = drive.Run(m, first)
	if s.diffed[0] != "poem.txt" {
		t.Errorf("diffed %v first, want the open file", s.diffed)
	}
	work(m)
	if len(s.diffed) != 6 {
		t.Errorf("diffed %v, want every file once", s.diffed)
	}
}

// TestWorkOnScreen checks only the files on screen are diffed, those
// scrolled to as they are, and a file far off screen keeps its counts but
// is diffed again to be opened.
func TestWorkOnScreen(t *testing.T) {
	r, commits := repo(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := git_util.NewBareRepo(fs, rel)
		for i := range 40 {
			b = b.Write(fmt.Sprintf("f%02d.txt", i), "x\n")
		}
		return b.Commit("many")
	})
	s := &slowReader{Repository: r, release: make(chan struct{})}
	close(s.release)
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 5)
	m, cmd := m.Open(s, commits[0].Hash, "", "")
	m = work(drive.Run(m, cmd))
	if n := len(s.diffed); n == 0 || n > 5 {
		t.Fatalf("diffed %v, want the files on screen", s.diffed)
	}
	m = press(m, "G")
	if last := s.diffed[len(s.diffed)-1]; last < "f35" || len(s.diffed) > 12 {
		t.Errorf("diffed %v, want the end of the list once there, not what was passed", s.diffed)
	}
	if !strings.Contains(lineWith(m, "f39.txt"), "+1") {
		t.Errorf("the last file's counts: %q", lineWith(m, "f39.txt"))
	}
	m = press(m, "g")
	if !strings.Contains(lineWith(m, "f00.txt"), "+1") {
		t.Errorf("the first file lost its counts: %q", lineWith(m, "f00.txt"))
	}
	before := len(s.diffed)
	m = press(m, "enter")
	if !strings.Contains(view(m), "+x") || len(s.diffed) != before+1 || s.diffed[before] != "f00.txt" {
		t.Errorf("opening a file far from where the list was: diffed %v:\n%s", s.diffed[before:], view(m))
	}
}

// TestCloseCancels checks closing the diff cancels its job, and the job's
// late reply changes nothing.
func TestCloseCancels(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		r, commits := repo(t, git_util.ChangeKinds)
		s := &slowReader{Repository: r, release: make(chan struct{})}
		defer close(s.release)
		m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
		m, cmd := m.Open(s, commits[0].Hash, "", "")
		m = drive.Run(m, cmd)
		m, job := m.Work()
		if job == nil {
			t.Fatal("no job to cancel")
		}
		reply := make(chan tea.Msg, 1)
		go func() { reply <- job() }()
		synctest.Wait()
		s.mu.Lock()
		ctxs := s.ctxs
		s.mu.Unlock()
		if len(ctxs) != 1 || ctxs[0].Err() != nil {
			t.Fatalf("the job is not reading: %d reads", len(ctxs))
		}

		m = m.Close()
		if err := ctxs[0].Err(); !errors.Is(err, context.Canceled) {
			t.Fatalf("closing the diff left its job's context %v", err)
		}
		closed := view(m)
		if m, cmd = m.Update(<-reply); m.IsOpen() || cmd != nil || view(m) != closed {
			t.Errorf("a cancelled job's reply changed the diff:\n%s", view(m))
		}
	})
}

// TestOtherViewsReplies checks a reply to another view's job, another
// repository's screen opened since, is not taken for its own.
func TestOtherViewsReplies(t *testing.T) {
	ra, ca := repo(t, git_util.ChangeKinds)
	rb, cb := repo(t, git_util.LinearHistory)
	a := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	a, late := a.Open(ra, ca[0].Hash, "", "")
	b := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	b, own := b.Open(rb, cb[0].Hash, "", "")
	if b, _ = b.Update(late()); strings.Contains(view(b), "poem.txt") {
		t.Fatalf("the other view's list was taken:\n%s", view(b))
	}
	b = work(drive.Run(b, own))
	if strings.Contains(view(b), "poem.txt") {
		t.Errorf("listed another repository's change:\n%s", view(b))
	}
	_ = a
}

// TestJobsInContext checks the jobs run in the view's context.
func TestJobsInContext(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	m := diff.New(ctx, diff.Styles{}, sizes).SetSize(100, 20)
	m, cmd := m.Open(r, commits[0].Hash, "", "")
	if m = drive.Run(m, cmd); !strings.Contains(view(m), "Failed to list changes:\n"+context.Canceled.Error()) {
		t.Errorf("listing in a cancelled context:\n%s", view(m))
	}
}

// TestStaleList checks the listing of a diff replaced before it arrived is
// dropped.
func TestStaleList(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	m, old := m.Open(r, commits[1].Hash, "", "")
	m, cmd := m.Open(r, commits[0].Hash, "", "")
	for _, order := range drive.Orders(2) {
		h := drive.Hold(m, tea.Batch(old, cmd))
		h.Deliver(order...)
		if got := h.Settle(); !strings.Contains(view(got), "D  gone.txt") {
			t.Errorf("replies in order %v showed another commit's list:\n%s", order, view(got))
		}
	}
}

// TestNotes checks what the view shows in place of a list.
func TestNotes(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	failing := failingReader{r}
	if m := open(t, failing, commits[0].Hash, "", ""); !strings.Contains(view(m), "Failed to list changes:\ndisk on fire") {
		t.Errorf("failed listing:\n%s", view(m))
	}
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	if m, _ = m.Open(r, commits[0].Hash, "", ""); !strings.Contains(view(m), "Loading…") {
		t.Errorf("before the list:\n%s", view(m))
	}
	// The same commit compared against itself changes nothing.
	m = open(t, r, commits[0].Hash, "", "")
	m, cmd := m.CompareWith(git.CommitRef(commits[0].Hash))
	if m = drive.Run(m, cmd); !strings.Contains(view(m), "(no changes)") {
		t.Errorf("no changes:\n%s", view(m))
	}
}

type failingReader struct{ *git.Repository }

func (failingReader) Compare(context.Context, string, string, bool) (git.Comparison, error) {
	return git.Comparison{}, errors.New("disk on fire")
}

// TestBarHeight checks that BarHeight is how many lines Bar renders: while
// the files are listed, over the list, and over an open file's diff.
func TestBarHeight(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	check := func(state string, m diff.Model, want int) {
		t.Helper()
		if got := m.BarHeight(); got != want {
			t.Errorf("%s: BarHeight = %d, want %d", state, got, want)
		}
		for _, notice := range []string{"", "a note"} {
			if got := strings.Count(m.Bar(notice), "\n") + 1; got != want {
				t.Errorf("%s, notice %q: Bar has %d lines, want %d", state, notice, got, want)
			}
		}
	}
	// The compare line and the rule; over a file, its line between them.
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	check("closed", m, 2)
	m, cmd := m.Open(r, commits[0].Hash, "", "main")
	check("listing", m, 2)
	m = work(drive.Run(m, cmd))
	check("list", m, 2)
	m = press(m, "enter")
	check("a file", m, 3)
	check("a file, narrow", m.SetSize(10, 20), 3)
	check("back to the list", press(m, "esc"), 2)
}
