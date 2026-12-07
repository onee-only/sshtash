// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// diffTab is a fake tab that asks the screen, on "d", to show the diff of
// files; its item 3 is open.
type diffTab struct {
	linkTab
	files []ext.DiffFile
}

func (d diffTab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	if k, ok := msg.(tea.KeyPressMsg); ok && k.String() == "d" {
		files := d.files
		return d, func() tea.Msg {
			return ext.DiffMsg{
				Title: "#3 v2 as sent",
				Files: files,
			}
		}
	}
	t, cmd := d.linkTab.Update(msg)
	d.linkTab = t.(linkTab)
	return d, cmd
}

func (d diffTab) SetSize(w, h int) ext.Tab {
	d.linkTab = d.linkTab.SetSize(w, h).(linkTab)
	return d
}

// withDiffTab offers a diffTab, Alpha, of files.
func withDiffTab(files []ext.DiffFile) func(*Model) {
	return func(m *Model) {
		*m = m.WithTabs(func(context.Context, ext.TabContext) []ext.Tab {
			return []ext.Tab{diffTab{
				linkTab: linkTab{
					fakeTab: fakeTab{title: "Alpha"},
					has:     true,
					open:    true,
				},
				files: files,
			}}
		}, access.Viewer{})
	}
}

// settle has the diff's files diffed, one at a time.
func settle(m Model) Model {
	for range 4 {
		m = drive.Send(m, nil)
	}
	return m
}

// TestTabDiff checks a diff a tab asks for is shown over it: the files,
// which are no commit's, one's diff, compared with nothing else; esc steps
// back to the tab, which a link still names.
func TestTabDiff(t *testing.T) {
	files := []ext.DiffFile{
		{
			Path:   "a.txt",
			Status: ext.ChangeModified,
			Old:    []byte("one\ntwo\n"),
			New:    []byte("one\nTWO\n"),
		},
		{
			Path:   "new.txt",
			Status: ext.ChangeAdded,
			New:    []byte("hello\n"),
		},
		{
			Path:   "b.txt",
			From:   "old.txt",
			Status: ext.ChangeRenamed,
			Old:    []byte("x\n"),
			New:    []byte("x\n"),
		},
	}
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withDiffTab(files))
	m = settle(drive.Press(m, "tab", "tab", "tab", "d"))
	out := plainView(m)
	for _, want := range []string{"#3 v2 as sent  3 files", "M  a.txt", "A  new.txt", "R  old.txt → b.txt", "+1 −1"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	if m = drive.Press(m, "y"); !strings.Contains(m.notice, "poem:3") {
		t.Errorf("y over the diff copied %q, not the tab's item", m.notice)
	}
	if m = drive.Press(m, "b"); m.picker.IsOpen() || !m.diff.IsOpen() {
		t.Error("b compared it with something else")
	}
	m = drive.Press(m, "enter")
	if out := plainView(m); !strings.Contains(out, "-two") || !strings.Contains(out, "+TWO") {
		t.Errorf("a.txt:\n%s", out)
	}
	if m = drive.Press(m, "esc"); !m.diff.IsOpen() {
		t.Fatal("esc from a file closed the diff")
	}
	m = drive.Press(m, "esc")
	if m.diff.IsOpen() || !strings.Contains(plainView(m), "Alpha started=true") {
		t.Errorf("esc from the list did not step back to the tab:\n%s", plainView(m))
	}
}

// TestTabDiffHunks checks files that are their hunks are shown as they
// are, numbered where they say, with no content to diff.
func TestTabDiffHunks(t *testing.T) {
	files := []ext.DiffFile{
		{
			Path:   "a.go",
			Status: ext.ChangeModified,
			Old:    []byte("ignored\n"),
			Hunks: []ext.DiffHunk{{
				OldStart: 40,
				OldCount: 2,
				NewStart: 40,
				NewCount: 2,
				Lines: []ext.DiffLine{
					{Op: ext.DiffContext, Text: "keep"},
					{Op: ext.DiffDelete, Text: "old"},
					{Op: ext.DiffAdd, Text: "new"},
				},
			}},
		},
		{
			Path:   "img.png",
			Status: ext.ChangeModified,
			Binary: true,
		},
		{
			Path:   "b.go",
			From:   "a_old.go",
			Status: ext.ChangeRenamed,
			Hunks:  []ext.DiffHunk{},
		},
	}
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withDiffTab(files))
	m = settle(drive.Press(m, "tab", "tab", "tab", "d"))
	if out := plainView(m); !strings.Contains(out, "3 files") || !strings.Contains(out, "+1 −1") {
		t.Errorf("the list:\n%s", out)
	}
	out := plainView(drive.Press(m, "enter"))
	for _, want := range []string{"@@ -41,2 +41,2 @@", "-old", "+new", "41", "42"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in a.go:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ignored") {
		t.Errorf("its content was diffed:\n%s", out)
	}
	if out := plainView(drive.Press(m, "down", "enter")); !strings.Contains(out, "Binary file not shown.") {
		t.Errorf("img.png:\n%s", out)
	}
	if out := plainView(drive.Press(m, "down", "down", "enter")); !strings.Contains(out, "Renamed without changes.") {
		t.Errorf("b.go:\n%s", out)
	}
}

// TestTabDiffTooLarge checks a file whose hunks are over the screen's
// file size is not shown, as its content would not be.
func TestTabDiffTooLarge(t *testing.T) {
	files := []ext.DiffFile{{
		Path:   "big.txt",
		Status: ext.ChangeModified,
		Hunks: []ext.DiffHunk{{
			NewCount: 1,
			Lines: []ext.DiffLine{{
				Op:   ext.DiffAdd,
				Text: strings.Repeat("x", int(sizes.FileSize)),
			}},
		}},
	}}
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withDiffTab(files))
	m = settle(drive.Press(m, "tab", "tab", "tab", "d"))
	if out := plainView(drive.Press(m, "enter")); !strings.Contains(out, "too large") || strings.Contains(out, "xxxx") {
		t.Errorf("big.txt:\n%s", out)
	}
}

// TestTabDiffEmpty checks a diff a tab asks for is shown in an empty
// repository too, taking the keys.
func TestTabDiffEmpty(t *testing.T) {
	files := []ext.DiffFile{{
		Path:   "a.txt",
		Status: ext.ChangeAdded,
		New:    []byte("hello\n"),
	}}
	m := newModel(t, func(fs billy.Filesystem) error { return git_util.InitBareRepo(fs, "repo") },
		metadata.Repo{Name: "empty", Path: "repo"}, withDiffTab(files))
	m = settle(drive.Press(m, "tab", "d"))
	if out := plainView(m); !strings.Contains(out, "#3 v2 as sent  1 file") || !strings.Contains(out, "A  a.txt") {
		t.Errorf("the diff is not shown:\n%s", out)
	}
	if out := plainView(drive.Press(m, "enter")); !strings.Contains(out, "+hello") {
		t.Errorf("a.txt:\n%s", out)
	}
	if m = drive.Press(m, "esc"); m.diff.IsOpen() || !strings.Contains(plainView(m), "Alpha started=true") {
		t.Errorf("esc did not step back to the tab:\n%s", plainView(m))
	}
}

// TestTabDiffNotShown checks a diff asked for by a tab not shown is not
// shown.
func TestTabDiffNotShown(t *testing.T) {
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withDiffTab(nil))
	m = drive.Send(m, tabMsg{
		id:  m.plugins[0].id,
		msg: ext.DiffMsg{Title: "late"},
	})
	if m.diff.IsOpen() {
		t.Error("a diff was shown over another tab")
	}
}
