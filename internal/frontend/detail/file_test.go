// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// The file view's own behaviour is tested in its package; these tests are
// of how the screen opens and closes it, moves it across revisions, and
// routes keys to it.

func newFileKindsModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.FileKinds), metadata.Repo{Name: "file-kinds", Path: "repo"})
}

// openPath walks the Code tab to the file at p and opens it.
func openPath(t *testing.T, m Model, p string) Model {
	t.Helper()
	m = enterPath(t, m, p)
	if m.file.Path() != p || strings.Contains(plainView(m), "Loading…") {
		t.Fatalf("file view not open on %s (open: %q):\n%s", p, m.file.Path(), plainView(m))
	}
	return m
}

// fileTop is the first line of the open file in view.
func fileTop(m Model) string {
	return strings.TrimSpace(ansi.Strip(strings.Split(m.file.View(), "\n")[0]))
}

// TestFileViewOpens opens a file from the Code tab and checks the path line
// replaces the tab bar over the file's text.
func TestFileViewOpens(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	if bar := lineWith(m, "/src/main.go"); !strings.HasPrefix(bar, "/src/main.go  7 lines · 63 B") {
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
}

// TestFileViewOpensAtItsRevision checks a file asked for at a revision
// pinned no longer is not opened at the one pinned since.
func TestFileViewOpensAtItsRevision(t *testing.T) {
	m := newFileKindsModel(t)
	entry := git.TreeEntry{Name: "main.go", Path: "src/main.go", Kind: git.EntryFile}
	m = drive.Send(m, code.OpenMsg{Entry: entry, Rev: "another"})
	if m.file.IsOpen() {
		t.Fatalf("opened the file listed at another revision:\n%s", plainView(m))
	}
	m = drive.Send(m, code.OpenMsg{Entry: entry, Rev: m.rev})
	if !m.file.IsOpen() {
		t.Errorf("did not open the file listed at the revision pinned:\n%s", plainView(m))
	}
}

// TestFileViewOpenKeys checks every key that opens a directory also opens a
// file.
func TestFileViewOpenKeys(t *testing.T) {
	m := cursorOn(t, switchTo(newFileKindsModel(t), tabCode), "crlf.txt")
	for _, key := range []string{"enter", "space", "l", "right"} {
		if got := drive.Press(m, key); got.file.Path() != "crlf.txt" {
			t.Errorf("%s opened %q, want crlf.txt", key, got.file.Path())
		}
	}
}

// TestFileViewEscCloses checks esc returns to the Code tab with the cursor on
// the file, rather than going back a revision.
func TestFileViewEscCloses(t *testing.T) {
	m := newFileKindsModel(t)
	m.back = []revState{{ref: m.ref, rev: m.rev}} // something esc could go back to
	m = openPath(t, m, "src/main.go")

	m = drive.Press(m, "esc")
	if m.file.IsOpen() || m.tab != tabCode || m.code.Dir() != "src" || len(m.back) != 1 {
		t.Fatalf("after esc: file %q tab %d dir %q back %d; want Code in src, the stack untouched",
			m.file.Path(), m.tab, m.code.Dir(), len(m.back))
	}
	if e, ok := m.code.Selected(); !ok || e.Path != "src/main.go" {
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
	if m = drive.Press(m, "tab", "shift+tab", "tab"); m.tab != tabCode || m.file.Path() != "crlf.txt" {
		t.Errorf("tab keys: tab %d file %q; want the file still open over Code", m.tab, m.file.Path())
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
	return drive.Press(pickWhere(t, m, isTag), "enter")
}

// TestFileViewFollowsRevision opens a file, switches to a revision that also
// has it, and checks it stays open with that revision's content; going back
// restores the first revision's content where it was scrolled to.
func TestFileViewFollowsRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = openPath(t, m, "kept.txt")
	if fileTop(m) != "1 │ changed" {
		t.Fatalf("HEAD kept.txt: %q", fileTop(m))
	}

	m = jumpToTag(t, m)
	if m.file.Path() != "kept.txt" || fileTop(m) != "1 │ one" || !strings.Contains(plainView(m), "v1 (tag") {
		t.Fatalf("at the tag: file %q, %q; want v1's kept.txt:\n%s", m.file.Path(), fileTop(m), plainView(m))
	}

	// Scroll, leave for the branch, and come back.
	m = drive.Press(m, "j", "j", "j")
	m = drive.Press(pickWhere(t, drive.Press(m, "b"), isBranch), "enter")
	if fileTop(m) != "1 │ changed" {
		t.Fatalf("back on the branch: %q", fileTop(m))
	}

	m = drive.Press(m, "esc") // closes the file
	m = drive.Press(m, "esc") // goes back to the tag
	if m.ref.Kind != git.RefTag || m.file.Path() != "kept.txt" || fileTop(m) != "4 │ more" {
		t.Errorf("after going back: ref %+v file %q at %q; want v1's at line 4", m.ref, m.file.Path(), fileTop(m))
	}
}

// TestFileViewClosesOnFile checks closing a file followed to another
// revision lists its directory there with the cursor on it.
func TestFileViewClosesOnFile(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = jumpToTag(t, openPath(t, m, "kept.txt")) // the root at v1 starts with gone/
	if m = drive.Press(m, "esc"); m.file.IsOpen() || m.code.Place() != (code.Place{Entry: "kept.txt"}) {
		t.Errorf("closed onto %+v, want the root on kept.txt", m.code.Place())
	}
}

// TestFileViewMissingAtRevision opens a file only the tag has, moves to the
// branch, and checks the view closes onto the nearest directory that exists.
func TestFileViewMissingAtRevision(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	m = jumpToTag(t, m)
	m = openPath(t, m, "gone/deep/old.txt")

	m = drive.Press(pickWhere(t, drive.Press(m, "b"), isBranch), "enter")
	if m.ref.Kind != git.RefBranch {
		t.Fatalf("ref %+v, want the branch", m.ref)
	}
	if m.file.IsOpen() || m.tab != tabCode || m.code.Dir() != "" {
		t.Errorf("file %q tab %d dir %q; want the file closed, Code at the root", m.file.Path(), m.tab, m.code.Dir())
	}
	if want := "/  · gone/deep/old.txt not found at " + git.ShortHash(m.rev); !strings.Contains(plainView(m), want) {
		t.Errorf("view lacks %q:\n%s", want, plainView(m))
	}
}

// TestFileViewMissingStale checks a file found missing at a revision the
// screen has since left does not close the file shown.
func TestFileViewMissingStale(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	m = drive.Send(m, file.MissingMsg{
		Rev:  "0000000000000000000000000000000000000000",
		Path: "src/main.go",
	})
	if !m.file.IsOpen() {
		t.Error("a revision left behind closed the file")
	}
}

// TestFileViewHints checks the screen's own keys are among the file view's
// hints.
func TestFileViewHints(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "crlf.txt")
	m, _ = m.Update(tea.WindowSizeMsg{Width: 200, Height: 30})
	footer := lineWith(m, "esc/q close")
	for _, want := range []string{"a blame", "d diff", "b branch/tag", "c copy remote"} {
		if !strings.Contains(footer, want) {
			t.Errorf("hints %q lack %q", footer, want)
		}
	}
	if m = drive.Press(m, ":"); lineWith(m, "enter find") == "" || strings.Contains(plainView(m), "branch/tag") {
		t.Errorf("hints while typing a query:\n%s", plainView(m))
	}
}

// TestFileViewRecolorsOnThemeChange checks a background reported while a
// file is open recolors it.
func TestFileViewRecolorsOnThemeChange(t *testing.T) {
	m := openPath(t, newFileKindsModel(t), "src/main.go")
	dark := m.View()
	if m = drive.Send(m, tea.BackgroundColorMsg{Color: color.White}); m.View() == dark || plainView(m) != ansi.Strip(dark) {
		t.Error("the light background did not recolor the file, or changed its text")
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
	if box := ansi.Strip(m.picker.View()); m.footer.Expanded() || !m.picker.Typing() || !strings.Contains(box, "?") {
		t.Errorf("help open %v, typing %v, picker:\n%s\nwant ? typed into the box", m.footer.Expanded(), m.picker.Typing(), box)
	}
}
