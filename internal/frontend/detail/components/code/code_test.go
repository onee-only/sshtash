// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package code_test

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

	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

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

// host stands in for the screen: it keeps what the tab asks of it.
type host struct {
	m     code.Model
	r     browse.Reader
	asked []tea.Msg
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	switch msg.(type) {
	case code.OpenMsg, code.DiffMsg:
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

// at lists the directory shown at rev and lets it arrive.
func (h host) at(rev string) host {
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(h.r, rev)
	return drive.Run(h, cmd)
}

// show is a 100×20 tab on r at rev.
func show(t *testing.T, r browse.Reader, rev string) host {
	t.Helper()
	return host{m: code.New(t.Context(), code.Styles{}).SetSize(100, 20), r: r}.at(rev)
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

// selected is the path under the cursor, "" for none.
func selected(h host) string {
	e, _ := h.m.Selected()
	return e.Path
}

// cursorOn moves the cursor, by keys, onto the entry at p.
func cursorOn(t *testing.T, h host, p string) host {
	t.Helper()
	for selected(h) != p {
		before := selected(h)
		if h = drive.Press(h, "j"); selected(h) == before {
			t.Fatalf("%s not listed in %q:\n%s", p, h.m.Dir(), view(h))
		}
	}
	return h
}

// TestLists checks the breadcrumb and the listing, directories marked, the
// cursor on the first entry, and the view exactly as tall as the height set.
func TestLists(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := show(t, r, commits[0].Hash)
	l := lines(h)
	if l[0] != "/" || !strings.HasPrefix(l[1], "> ") || len(l) != 20 {
		t.Errorf("breadcrumb, cursor or height wrong:\n%s", view(h))
	}
	for _, want := range []string{"  internal/", "  README.md", "  go.mod"} {
		if !strings.Contains(view(h), want) {
			t.Errorf("listing lacks %q:\n%s", want, view(h))
		}
	}
	if h.m.Dir() != "" || selected(h) == "" || h.m.Place() != (code.Place{Entry: selected(h)}) {
		t.Errorf("Dir %q, selected %q, Place %+v", h.m.Dir(), selected(h), h.m.Place())
	}
	if hints := h.m.Hints(); len(hints) != 1 || hints[0].Desc != "diff" {
		t.Errorf("hints = %+v", hints)
	}
}

// TestLoading checks the tab says so until the listing arrives, and loads
// nothing more once it has.
func TestLoading(t *testing.T) {
	r, commits := repo(t, moving)
	h := host{m: code.New(t.Context(), code.Styles{}).SetSize(100, 20), r: r}
	if _, cmd := h.m.Load(r, ""); cmd != nil || !strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("without a revision: loaded %v:\n%s", cmd != nil, view(h))
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Load(r, commits[0].Hash)
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a second listing started while the first runs")
	}
	// Another revision is listed even while this one still is.
	other, next := h.m.Load(r, commits[1].Hash)
	if next == nil {
		t.Fatal("another revision was not listed while the first one ran")
	}
	if got := drive.Run(host{m: other, r: r}, tea.Batch(cmd, next)); got.m.Dir() != "" || strings.HasPrefix(view(got), "Loading…") {
		t.Errorf("both listings arrived:\n%s", view(got))
	}
	h = drive.Run(h, cmd)
	if _, again := h.m.Load(r, commits[0].Hash); again != nil {
		t.Error("a listed directory was listed again")
	}
	if h = drive.Press(h.at(""), "j"); h.m.Dir() != "" {
		t.Error("moved without a revision")
	}
}

// TestEntersAndLeaves checks every key that enters a directory does, and
// every key that leaves it returns to the parent with the cursor on it.
func TestEntersAndLeaves(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := cursorOn(t, show(t, r, commits[0].Hash), "internal")
	for _, key := range []string{"enter", "space", "l", "right"} {
		in := drive.Press(h, key)
		if in.m.Dir() != "internal" || !strings.Contains(view(in), "db/") || lines(in)[0] != "/internal" {
			t.Fatalf("%s: in %q:\n%s", key, in.m.Dir(), view(in))
		}
	}
	in := drive.Press(h, "l")
	for _, key := range []string{"h", "left", "backspace", "-"} {
		out := drive.Press(in, key)
		if out.m.Dir() != "" || selected(out) != "internal" {
			t.Errorf("%s: in %q on %q, want the root on internal", key, out.m.Dir(), selected(out))
		}
	}
	if out := drive.Press(h, "h"); out.m.Dir() != "" || selected(out) != "internal" {
		t.Errorf("h at the root moved: %q on %q", out.m.Dir(), selected(out))
	}
}

// TestAsksTheScreen checks choosing a file asks to open it, and d asks for
// the revision's diff.
func TestAsksTheScreen(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := cursorOn(t, show(t, r, commits[0].Hash), "go.mod")
	for _, key := range []string{"enter", "space", "l", "right"} {
		got, ok := drive.Press(h, key).last().(code.OpenMsg)
		if !ok || got.Entry.Path != "go.mod" || got.Entry.Kind == git.EntryDir {
			t.Errorf("%s asked %+v", key, got)
		}
	}
	if got := drive.Press(h, "d").last(); got != (code.DiffMsg{Commit: commits[0].Hash}) {
		t.Errorf("d asked %+v", got)
	}
}

// TestShow checks Show moves the cursor at once in a directory listed
// already, and once the listing arrives otherwise; Resume puts the tab back
// at a Place.
func TestShow(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	h := show(t, r, commits[0].Hash)
	if h.m = h.m.Show("", "go.mod"); selected(h) != "go.mod" {
		t.Errorf("Show in the listed directory: cursor on %q", selected(h))
	}
	h.m = h.m.Show("internal", "internal/db")
	if !strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("another directory is not loading:\n%s", view(h))
	}
	if h = h.at(commits[0].Hash); h.m.Place() != (code.Place{Dir: "internal", Entry: "internal/db"}) {
		t.Errorf("Place = %+v", h.m.Place())
	}
	place := h.m.Place()
	h.m = h.m.Show("", "")
	if h = h.at(commits[0].Hash); h.m.Dir() != "" {
		t.Fatalf("at the root: %q", h.m.Dir())
	}
	h.m = h.m.Resume(place)
	if h = h.at(commits[0].Hash); h.m.Place() != place {
		t.Errorf("resumed at %+v, want %+v", h.m.Place(), place)
	}
}

// TestFollowsRevision checks the directory is kept at another revision, and
// a selection asked for after Reset waits for that revision's listing.
func TestFollowsRevision(t *testing.T) {
	r, commits := repo(t, moving)
	h := cursorOn(t, drive.Press(cursorOn(t, show(t, r, commits[1].Hash), "a"), "enter"), "a/y.txt")
	h.m = h.m.Reset().Show("a", "a/y.txt")
	if h = h.at(commits[0].Hash); h.m.Dir() != "a" || selected(h) != "a/y.txt" {
		t.Errorf("at the next commit: in %q on %q", h.m.Dir(), selected(h))
	}
}

// moving has a/b/c/x.go in its first commit, and a/b a file in the second,
// sorted after a/a.txt.
func moving(fs billy.Filesystem, rel string) *git_util.Builder {
	b := git_util.NewBareRepo(fs, rel).
		Write("a/b/c/x.go", "package c\n").
		Write("a/y.txt", "y\n").
		Write("z.txt", "z\n").
		Commit("first")
	b.Remove("a/b/c/x.go")
	wtfs := b.Worktree().Filesystem() // Remove leaves the emptied directories
	for _, dir := range []string{"a/b/c", "a/b"} {
		_ = wtfs.Remove(dir)
	}
	return b.Write("a/a.txt", "0\n").Write("a/b", "now a file\n").Commit("b is a file")
}

// TestMissingClimbs checks a directory the revision does not have is
// replaced by its nearest ancestor, with a note, and the cursor on the way to
// the missing one; the note lasts until ClearNote.
func TestMissingClimbs(t *testing.T) {
	r, commits := repo(t, moving)
	h := show(t, r, commits[1].Hash)
	for _, p := range []string{"a", "a/b", "a/b/c"} {
		h = drive.Press(cursorOn(t, h, p), "enter")
	}
	h = h.at(commits[0].Hash)
	want := "/a  · b/c not found at " + git.ShortHash(commits[0].Hash)
	if h.m.Dir() != "a" || lines(h)[0] != want || selected(h) != "a/b" || !strings.Contains(view(h), "y.txt") {
		t.Fatalf("in %q on %q:\n%s", h.m.Dir(), selected(h), view(h))
	}
	if h.m = h.m.ClearNote(); lines(h)[0] != "/a" {
		t.Errorf("after ClearNote: %q", lines(h)[0])
	}
}

// TestShowMissing checks a file the revision does not have is shown as its
// nearest directory, with a note, the cursor on the way to it.
func TestShowMissing(t *testing.T) {
	r, commits := repo(t, moving)
	h := show(t, r, commits[0].Hash)
	h.m = h.m.ShowMissing("", "gone/deep/old.txt")
	if l := lines(h)[0]; l != "/  · gone/deep/old.txt not found at "+git.ShortHash(commits[0].Hash) {
		t.Errorf("breadcrumb %q", l)
	}
	h.m = h.m.ShowMissing("a", "a/b/c/x.go")
	if h = h.at(commits[0].Hash); selected(h) != "a/b" || !strings.Contains(lines(h)[0], "b/c/x.go not found") {
		t.Errorf("on %q:\n%s", selected(h), view(h))
	}
}

// failingTree fails every listing of one directory with an error other than
// a missing path.
type failingTree struct {
	browse.Reader
	dir string
}

func (f failingTree) Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error) {
	if dir == f.dir {
		return nil, errors.New("disk on fire")
	}
	return f.Reader.Tree(ctx, rev, dir)
}

// TestTreeError checks a real failure is shown in place of the listing
// instead of climbing.
func TestTreeError(t *testing.T) {
	r, commits := repo(t, moving)
	h := drive.Press(cursorOn(t, show(t, failingTree{r, "a"}, commits[0].Hash), "a"), "enter")
	if h.m.Dir() != "a" || !strings.HasPrefix(view(h), "Failed to load tree:\ndisk on fire") {
		t.Errorf("in %q:\n%s", h.m.Dir(), view(h))
	}
	if _, ok := h.m.Selected(); ok {
		t.Error("an entry is selected in a failed listing")
	}
}

// TestEmpty checks an empty tree says so.
func TestEmpty(t *testing.T) {
	r, commits := repo(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("a/.keep", "").Commit("x")
	})
	h := show(t, emptyTree{r}, commits[0].Hash)
	if !strings.HasPrefix(view(h), "/\n(empty)") {
		t.Errorf("view:\n%s", view(h))
	}
}

// emptyTree lists nothing.
type emptyTree struct{ browse.Reader }

func (emptyTree) Tree(context.Context, string, string) ([]git.TreeEntry, error) { return nil, nil }

// TestStaleListing checks a listing asked for before another is dropped, in
// whichever order the replies come, and so is one for a directory left for
// one listed already.
func TestStaleListing(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	for _, order := range drive.Orders(2) {
		h := cursorOn(t, show(t, r, commits[0].Hash), "internal")
		held := drive.Hold(h, nil)
		held.Press("enter", "h", "k", "enter") // into internal, out before it is listed, and into docs
		if held.Len() != 2 {
			t.Fatalf("%d listings held, want 2", held.Len())
		}
		held.Deliver(order...)
		if got := held.Settle(); got.m.Dir() != "docs" || strings.Contains(view(got), "db/") || strings.HasPrefix(view(got), "Loading…") {
			t.Errorf("replies in order %v: in %q:\n%s", order, got.m.Dir(), view(got))
		}
	}

	h := cursorOn(t, show(t, r, commits[0].Hash), "internal")
	h, cmd := h.Update(drive.Key("enter"))
	late := drive.Replies(cmd)
	h = drive.Press(h, "h") // back to the root, listed already
	for _, msg := range late {
		h = drive.Send(h, msg)
	}
	if h.m.Dir() != "" || strings.Contains(view(h), "db/") || strings.HasPrefix(view(h), "Loading…") {
		t.Errorf("internal's listing arrived after leaving it, and was shown:\n%s", view(h))
	}
}

// TestJobsStopWithTheContext checks the tab's listings run in its context.
func TestJobsStopWithTheContext(t *testing.T) {
	r, commits := repo(t, git_util.FileTree)
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	h := host{m: code.New(ctx, code.Styles{}).SetSize(100, 20), r: r}.at(commits[0].Hash)
	if !strings.HasPrefix(view(h), "Failed to load tree:\n"+context.Canceled.Error()) {
		t.Errorf("in a cancelled context:\n%s", view(h))
	}
}

// many is a tree of 40 files.
func many(fs billy.Filesystem, rel string) *git_util.Builder {
	b := git_util.NewBareRepo(fs, rel)
	for i := range 40 {
		b.Write(fmt.Sprintf("f%02d.txt", i), "x\n")
	}
	return b.Commit("many")
}

// TestWindowFollowsCursor moves the cursor from end to end on a short
// screen and checks the rows in view are the whole listing, as a screen tall
// enough to hold it shows it, cut at some offset, with the cursor in it; a
// shrinking screen keeps the cursor in view too.
func TestWindowFollowsCursor(t *testing.T) {
	r, commits := repo(t, many)
	short := show(t, r, commits[0].Hash)
	short.m = short.m.SetSize(100, 6)
	tall := short
	tall.m = tall.m.SetSize(100, 60)
	for i := range 80 {
		key := "j"
		if i >= 39 {
			key = "k"
		}
		full := strings.Join(lines(tall)[1:41], "\n")
		got := strings.Join(lines(short)[1:], "\n")
		if !strings.Contains(full, got) || !strings.Contains(got, "> "+selected(tall)) {
			t.Fatalf("step %d: not a cut of the listing with the cursor in it:\n%s", i, got)
		}
		short, tall = drive.Press(short, key), drive.Press(tall, key)
	}
	tall = drive.Press(tall, strings.Split(strings.Repeat("j", 39), "")...)
	tall.m = tall.m.SetSize(100, 4)
	if !strings.Contains(view(tall), "> f39.txt") {
		t.Errorf("after shrinking the cursor is out of view:\n%s", view(tall))
	}
}

// waitingTree lists nothing until its context is done, saying so on ended.
type waitingTree struct {
	browse.Reader
	ended chan error
}

func (w waitingTree) Tree(ctx context.Context, _, _ string) ([]git.TreeEntry, error) {
	<-ctx.Done()
	w.ended <- ctx.Err()
	return nil, ctx.Err()
}

// TestResetCancels checks a listing the tab no longer wants, the revision
// reset, is cancelled, not only its reply dropped.
func TestResetCancels(t *testing.T) {
	r, commits := repo(t, moving)
	w := waitingTree{Reader: r, ended: make(chan error, 1)}
	m, cmd := code.New(t.Context(), code.Styles{}).SetSize(100, 20).Load(w, commits[0].Hash)
	go cmd()
	m.Reset()
	if err := <-w.ended; !errors.Is(err, context.Canceled) {
		t.Errorf("the listing ended with %v", err)
	}
}
