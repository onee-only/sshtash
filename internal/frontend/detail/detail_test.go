// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-git/v6/plumbing"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// fixture builds a repository at "repo" inside fs.
type fixture func(fs billy.Filesystem) error

// builder adapts a Builder-returning fixture.
func builder(f func(billy.Filesystem, string) *git_util.Builder) fixture {
	return func(fs billy.Filesystem) error { return f(fs, "repo").Err() }
}

// newModel builds the fixture, then a detail screen over it, sized 100×30 and
// with Init's whole load chain (open, HEAD, refs, tip, README) applied
// synchronously. configure, if given, runs before Init.
func newModel(t *testing.T, build fixture, repo metadata.Repo, configure ...func(*Model)) Model {
	t.Helper()
	return newModelIn(t, t.Context(), build, repo, configure...)
}

// newModelIn is newModel in the session context ctx.
func newModelIn(t *testing.T, ctx context.Context, build fixture, repo metadata.Repo, configure ...func(*Model)) Model {
	t.Helper()
	fs := memfs.New()
	if err := build(fs); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	open := func(metadata.Repo) (Git, error) { return git.Open(fs, "repo") }
	m := New(ctx, repo, open, "ssh://example/"+repo.Path, true)
	m.SetSize(100, 30)
	for _, c := range configure {
		c(&m)
	}
	return drive.Run(m, m.Init()) //nolint:contextcheck // the screen keeps ctx, as a tea.Model has to
}

func newFileTreeModel(t *testing.T) Model {
	t.Helper()
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{
		Name:        "file-tree",
		Path:        "repo",
		Description: "a nested directory layout fixture",
	})
	return m
}

// pickWhere moves the open picker's cursor, by keys, onto the first ref
// that match accepts.
func pickWhere(t *testing.T, m Model, match func(git.Ref) bool) Model {
	t.Helper()
	for range len(m.branches) + len(m.tags) {
		m = drive.Press(m, "k")
	}
	for {
		r, ok := m.picker.Selected()
		if ok && match(r) {
			return m
		}
		if m = drive.Press(m, "j"); !ok {
			break
		}
		if next, _ := m.picker.Selected(); next == r {
			break
		}
	}
	t.Fatal("no such ref in the picker")
	return m
}

func isBranch(r git.Ref) bool { return r.Kind == git.RefBranch }
func isTag(r git.Ref) bool    { return r.Kind == git.RefTag }

// cursorOn puts the Code cursor on the entry at p in the listing shown.
func cursorOn(t *testing.T, m Model, p string) Model {
	t.Helper()
	i := entryIndex(m.codeEntries, p)
	if i < 0 {
		t.Fatalf("%s not listed in %q", p, m.codePath)
	}
	m.codeCursor = i
	return m
}

// enterPath walks the Code tab from the listing shown to p, pressing enter on
// each part of it: it ends in the directory p, or with the file p open.
func enterPath(t *testing.T, m Model, p string) Model {
	t.Helper()
	if m.tab != tabCode {
		m = switchTo(m, tabCode)
	}
	parts := strings.Split(p, "/")
	for i := range parts {
		m = drive.Press(cursorOn(t, m, strings.Join(parts[:i+1], "/")), "enter")
	}
	return m
}

// switchTo makes t the active tab and runs its load.
func switchTo(m Model, t tab) Model {
	m, cmd := m.switchTab(t)
	return drive.Run(m, cmd)
}

func plainView(m Model) string { return ansi.Strip(m.View()) }

// lineWith returns the first plain view line containing s, or "".
func lineWith(m Model, s string) string {
	for _, l := range strings.Split(plainView(m), "\n") {
		if strings.Contains(l, s) {
			return l
		}
	}
	return ""
}

func TestHeaderShowsNameAndDescription(t *testing.T) {
	m := newFileTreeModel(t)
	view := m.View()
	if !strings.Contains(view, "file-tree") {
		t.Error("View does not contain the repository name")
	}
	if !strings.Contains(view, "nested directory layout") {
		t.Error("View does not contain the description")
	}
}

func TestReadmeRendered(t *testing.T) {
	m := newFileTreeModel(t)
	if m.rev == "" || m.readmeRev != m.rev {
		t.Fatalf("README not loaded for the pinned revision %q (loaded for %q)", m.rev, m.readmeRev)
	}
	if !m.readmeFound {
		t.Fatal("README not found for FileTree fixture, which has README.md")
	}
	if plain := ansi.Strip(m.readmeView()); !strings.Contains(plain, "tree fixture") {
		t.Errorf("rendered README missing heading text; got:\n%s", plain)
	}
}

func TestTipCommitLoaded(t *testing.T) {
	m := newFileTreeModel(t)
	if m.tipCommit == nil {
		t.Fatal("tip commit not loaded")
	}
	if m.tipCommit.Subject != "scaffold project tree" {
		t.Errorf("tip subject = %q, want %q", m.tipCommit.Subject, "scaffold project tree")
	}
	if m.rev != m.tipCommit.Hash {
		t.Errorf("rev = %q, want it pinned to the tip %q", m.rev, m.tipCommit.Hash)
	}
}

func TestOpenFailureIsReported(t *testing.T) {
	open := func(metadata.Repo) (Git, error) { return nil, errors.New("disk on fire") }
	m := New(context.Background(), metadata.Repo{Name: "broken", Path: "repo"}, open, "", true)
	m.SetSize(100, 30)
	m = drive.Run(m, m.Init())
	plain := plainView(m)
	if !strings.Contains(plain, "Failed to open repository") || !strings.Contains(plain, "disk on fire") {
		t.Errorf("open failure not shown; got:\n%s", plain)
	}
	// Only esc does anything until the repository is open.
	if m = drive.Press(m, "tab", "b"); m.picker.IsOpen() || m.tab != tabReadme {
		t.Errorf("keys acted on an unopened repository: tab=%d picker=%v", m.tab, m.picker.IsOpen())
	}
}

func TestEmptyRepository(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error { return git_util.InitBareRepo(fs, "repo") },
		metadata.Repo{Name: "empty", Path: "repo"})
	plain := plainView(m)
	if !strings.Contains(plain, "This repository is not initialized.") {
		t.Errorf("empty repository not reported; got:\n%s", plain)
	}
	// The notice replaces the control row and tabs.
	for _, tab := range []string{"README", "Code", "History"} {
		if strings.Contains(plain, tab) {
			t.Errorf("uninitialized view still shows the %s tab:\n%s", tab, plain)
		}
	}
	if m = drive.Press(m, "tab", "b"); m.picker.IsOpen() || m.tab != tabReadme {
		t.Errorf("keys acted on an uninitialized repository: tab=%d picker=%v", m.tab, m.picker.IsOpen())
	}
}

// brokenHead is a repository whose HEAD cannot be read (as opposed to an
// empty repository, whose HEAD just does not lead to a commit yet).
type brokenHead struct{ *git.Repository }

func (brokenHead) HeadRef(context.Context) (git.Ref, error) {
	return git.Ref{}, errors.New("bad sector")
}

func TestHeadFailureIsReported(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	open := func(metadata.Repo) (Git, error) {
		r, err := git.Open(fs, "repo")
		return brokenHead{r}, err
	}
	m := New(context.Background(), metadata.Repo{Name: "linear", Path: "repo"}, open, "", true)
	m.SetSize(100, 30)
	m = drive.Run(m, m.Init())

	plain := plainView(m)
	if !strings.Contains(plain, "Failed to read HEAD") || !strings.Contains(plain, "bad sector") {
		t.Errorf("HEAD failure not shown; got:\n%s", plain)
	}
	if m.rev != "" {
		t.Errorf("rev = %q; a HEAD failure must not fall back to another ref", m.rev)
	}
}

// TestCodeTabShowsNamesOnly checks that Code rows show just the entry name:
// no size, date or commit subject.
func TestCodeTabShowsNamesOnly(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = switchTo(m, tabCode)

	for _, name := range []string{"README.md", "main.go"} {
		l := strings.TrimSpace(strings.TrimPrefix(strings.TrimSpace(lineWith(m, name)), ">"))
		if l != name {
			t.Errorf("%s row = %q, want just the name", name, l)
		}
	}
}

func TestEnterAndLeaveDirectory(t *testing.T) {
	m := switchTo(newFileTreeModel(t), tabCode)

	idx := -1
	for i, e := range m.codeEntries {
		if e.Name == "internal" {
			idx = i
		}
	}
	if idx < 0 {
		t.Fatal("internal directory not in root listing")
	}
	m.codeCursor = idx

	for _, key := range []string{"enter", "space", "l", "right"} {
		in := drive.Press(m, key)
		if in.tab != tabCode || in.codePath != "internal" {
			t.Fatalf("%s: tab = %d, codePath = %q; want Code tab in internal", key, in.tab, in.codePath)
		}
		if !strings.Contains(plainView(in), "db/") {
			t.Errorf("%s: entered directory view missing db/; got:\n%s", key, plainView(in))
		}
	}

	in := drive.Press(m, "l")
	for _, key := range []string{"h", "left", "backspace", "-"} {
		out := drive.Press(in, key)
		if out.tab != tabCode || out.codePath != "" {
			t.Fatalf("%s: tab = %d, codePath = %q; want Code tab at root", key, out.tab, out.codePath)
		}
		// Leaving a directory puts the cursor back on it.
		if e, ok := out.currentEntry(); !ok || e.Name != "internal" {
			t.Errorf("%s: cursor on %q after leaving internal/, want internal", key, e.Name)
		}
	}
}

func TestHistoryTab(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"})
	m = switchTo(m, tabHistory)
	for _, c := range commitsOf(t, m) {
		if !strings.Contains(plainView(m), git.ShortHash(c.Hash)+" "+c.Subject) {
			t.Errorf("history view missing %q; got:\n%s", c.Subject, plainView(m))
		}
	}
	if footer := lineWith(m, "esc/q"); !strings.Contains(footer, "enter view rev") || !strings.Contains(footer, "d diff") {
		t.Errorf("hints %q lack the tab's", footer)
	}
}

func TestHistoryPaginates(t *testing.T) {
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"},
		func(m *Model) { m.history = m.history.WithPageSize(2) })
	m = switchTo(m, tabHistory)
	if !strings.Contains(lineWith(m, "esc/q"), "page") {
		t.Errorf("hints %q do not offer paging", lineWith(m, "esc/q"))
	}
	// The page keys are the tab's, not the screen's: l and h page, and
	// the tab stays.
	if m = drive.Press(m, "l"); m.tab != tabHistory || m.history.Place().Page != 1 || !strings.Contains(plainView(m), "initial commit") {
		t.Fatalf("after l: tab %d, %+v:\n%s", m.tab, m.history.Place(), plainView(m))
	}
	if m = drive.Press(m, "h"); m.tab != tabHistory || m.history.Place().Page != 0 {
		t.Fatalf("after h: tab %d, %+v", m.tab, m.history.Place())
	}
}

// TestRevisionPinnedUntilReselected moves the branch after the screen has
// resolved it and checks that the tabs keep showing the pinned commit until
// the ref is selected again.
func TestRevisionPinnedUntilReselected(t *testing.T) {
	var b *git_util.Builder
	m := newModel(t, func(fs billy.Filesystem) error {
		b = git_util.LinearHistory(fs, "repo")
		return b.Err()
	}, metadata.Repo{Name: "linear", Path: "repo"})
	pinned := m.rev

	if err := b.Write("late.txt", "late\n").Commit("pushed after opening").Err(); err != nil {
		t.Fatalf("commit: %v", err)
	}

	m = switchTo(m, tabHistory)
	if m.rev != pinned || !strings.Contains(historyCursor(m), "print greeting") {
		t.Errorf("history followed the moved branch: rev %s, newest %q", m.rev, historyCursor(m))
	}

	m, cmd := m.selectRef(m.ref)
	m = drive.Run(m, cmd)
	if m.rev == pinned || m.tipCommit.Subject != "pushed after opening" {
		t.Errorf("re-selecting the ref did not pick up its new tip: tip %q", m.tipCommit.Subject)
	}
	if !strings.Contains(historyCursor(m), "pushed after opening") {
		t.Errorf("history not reloaded for the new tip; newest %q", historyCursor(m))
	}
}

// TestPickerDistinguishesBranchAndTag selects a tag that shares its name with
// a branch and checks that the tag, not the branch, is what gets shown.
func TestPickerDistinguishesBranchAndTag(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		b := git_util.NewBareRepo(fs, "repo").
			Write("f.txt", "1\n").Commit("tagged commit").Tag("same")
		def := b.DefaultBranch()
		return b.Branch("same").Write("f.txt", "2\n").Commit("branch commit").Checkout(def).Err()
	}, metadata.Repo{Name: "same", Path: "repo"})

	m = drive.Press(pickWhere(t, drive.Press(m, "b"), func(r git.Ref) bool { return r.Kind == git.RefTag && r.Name == "same" }), "enter")
	if m.ref.Full != "refs/tags/same" || m.tipCommit == nil || m.tipCommit.Subject != "tagged commit" {
		t.Fatalf("selected tag resolved to %q (tip %+v), want refs/tags/same at tagged commit", m.ref.Full, m.tipCommit)
	}
	if !strings.Contains(plainView(m), "same (tag -> "+git.ShortHash(m.rev)+")") {
		t.Errorf("control row does not mark the tag; got:\n%s", plainView(m))
	}

	// Reopening the picker puts the cursor on the tag, not the branch.
	m = drive.Press(m, "b")
	if r, _ := m.picker.Selected(); r.Full != "refs/tags/same" {
		t.Errorf("picker cursor on %q, want refs/tags/same", r.Full)
	}
}

// TestPickerScrollsToCursor opens the picker on a repository with more refs
// than fit and checks the highlighted ref stays visible as the cursor moves.
func TestPickerScrollsToCursor(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		b := git_util.NewBareRepo(fs, "repo").Write("f.txt", "1\n").Commit("base")
		def := b.DefaultBranch()
		for i := range 30 {
			b.Branch(fmt.Sprintf("b%02d", i))
		}
		return b.Checkout(def).Err()
	}, metadata.Repo{Name: "many", Path: "repo"})

	m = drive.Press(m, "b")
	for range 40 {
		m = drive.Press(m, "k")
	}
	if !strings.Contains(plainView(m), "> b00") {
		t.Errorf("cursor at the top ref not visible; got:\n%s", plainView(m))
	}
	for range 20 {
		m = drive.Press(m, "j")
	}
	if !strings.Contains(plainView(m), "> b20") {
		t.Errorf("cursor ref b20 not visible; got:\n%s", plainView(m))
	}
}

func TestOnlyTabKeysSwitchTabs(t *testing.T) {
	m := newFileTreeModel(t)
	start := m.tab

	for _, k := range []string{"h", "l"} {
		if m = drive.Press(m, k); m.tab != start {
			t.Fatalf("%q switched tabs: %d -> %d", k, start, m.tab)
		}
	}
	if m = drive.Press(m, "tab"); m.tab == start {
		t.Fatal("tab did not switch tabs")
	}
	if m = drive.Press(m, "shift+tab"); m.tab != start {
		t.Fatalf("shift+tab did not return to the start tab; tab = %d", m.tab)
	}
}

func TestReadmeTabHiddenWhenAbsent(t *testing.T) {
	m := newModel(t, builder(git_util.MultiAuthor), metadata.Repo{Name: "multi", Path: "repo"})
	if m.showReadme() {
		t.Fatal("README tab still offered for a repo with no README")
	}
	if m.tab == tabReadme {
		t.Fatalf("active tab still README; want it moved off, got %d", m.tab)
	}
	if plain := plainView(m); strings.Contains(plain, "README") {
		t.Errorf("view still shows the README tab; got:\n%s", plain)
	}
}

func TestRefPickerOpens(t *testing.T) {
	m := drive.Press(newFileTreeModel(t), "b")
	if !m.picker.IsOpen() {
		t.Fatal("picker did not open")
	}
	if !strings.Contains(plainView(m), "Branches") {
		t.Errorf("open picker view missing Branches header; got:\n%s", plainView(m))
	}
}

func TestCopyRemote(t *testing.T) {
	m := newFileTreeModel(t)
	if _, cmd := m.Update(drive.Key("c")); cmd == nil {
		t.Fatal("c returned no command (expected a clipboard write)")
	}
	if !strings.Contains(plainView(m), "c copy remote") {
		t.Error("footer missing the copy hint")
	}

	m.remoteAddr = ""
	if _, cmd := m.Update(drive.Key("c")); cmd != nil {
		t.Error("c without a remote address still produced a command")
	}
	if strings.Contains(plainView(m), "copy remote") {
		t.Error("footer offers copying a remote address that does not exist")
	}
}

// TestFallbackToTag opens a repository with a tag but no branches (HEAD names
// a branch that is gone) and checks that the tag is opened instead of the
// repository being reported as uninitialized.
func TestFallbackToTag(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		b := git_util.NewBareRepo(fs, "repo").
			Write("f.txt", "1\n").Commit("tagged commit").Tag("v1")
		def := b.DefaultBranch()
		if err := b.Err(); err != nil {
			return err
		}
		return b.Repository().Storer.RemoveReference(plumbing.NewBranchReferenceName(def))
	}, metadata.Repo{Name: "tag-only", Path: "repo"})

	if m.ref.Full != "refs/tags/v1" {
		t.Fatalf("ref = %+v, want the fallback tag refs/tags/v1", m.ref)
	}
	if m.tipCommit == nil || m.tipCommit.Subject != "tagged commit" {
		t.Fatalf("tip = %+v, want \"tagged commit\"", m.tipCommit)
	}
	if plain := plainView(m); strings.Contains(plain, "not initialized") {
		t.Errorf("a repository with a tag is reported as uninitialized:\n%s", plain)
	}
}

// TestReadmeTooLarge checks that a README over browse.MaxBlobSize is reported by
// name instead of being rendered.
func TestReadmeTooLarge(t *testing.T) {
	m := newModel(t, func(fs billy.Filesystem) error {
		return git_util.NewBareRepo(fs, "repo").
			Write("README.md", strings.Repeat("a", browse.MaxBlobSize+1)).
			Commit("huge readme").Err()
	}, metadata.Repo{Name: "huge", Path: "repo"})

	if m.tab != tabReadme {
		t.Fatalf("tab = %d, want README (the file exists, it is just too large)", m.tab)
	}
	if plain := plainView(m); !strings.Contains(plain, "README.md is too large to display") {
		t.Errorf("oversized README not reported; got:\n%s", plain)
	}
}
