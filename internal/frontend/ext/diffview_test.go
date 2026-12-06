// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package ext_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// TestDiffView checks a DiffView lists files that are no commit's, shows
// one's diff, is compared with nothing else, and steps back out.
func TestDiffView(t *testing.T) {
	files := []ext.DiffFile{
		{Path: "a.txt", Status: ext.ChangeModified, Old: []byte("one\ntwo\n"), New: []byte("one\nTWO\n")},
		{Path: "new.txt", Status: ext.ChangeAdded, New: []byte("hello\n")},
		{Path: "b.txt", From: "old.txt", Status: ext.ChangeRenamed, Old: []byte("x\n"), New: []byte("x\n")},
	}
	v, cmd := ext.NewDiffView(t.Context(), ext.Theme{}, "#3 v2 on main", files, 0)
	v = drive.Run(v.SetSize(80, 20), cmd)
	for range 4 { // the files are diffed one at a time
		v = drive.Send(v, nil)
	}
	out := ansi.Strip(v.View())
	for _, want := range []string{"#3 v2 on main  3 files", "M  a.txt", "A  new.txt", "R  old.txt → b.txt", "+1 −1"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in\n%s", want, out)
		}
	}
	v = drive.Press(v, "b")
	if !v.IsOpen() || !strings.Contains(ansi.Strip(v.View()), "#3 v2 on main") {
		t.Error("b compared it with something else")
	}
	v = drive.Press(v, "enter")
	if out := ansi.Strip(v.View()); !strings.Contains(out, "-two") || !strings.Contains(out, "+TWO") {
		t.Errorf("a.txt:\n%s", out)
	}
	if v = drive.Press(v, "esc"); !v.IsOpen() {
		t.Fatal("esc from a file closed the view")
	}
	if v = drive.Press(v, "esc"); v.IsOpen() {
		t.Error("esc from the list did not close it")
	}
}

// TestDiffViewHunks checks files that are their hunks are shown as they
// are, numbered where they say, with no content to diff.
func TestDiffViewHunks(t *testing.T) {
	files := []ext.DiffFile{
		{Path: "a.go", Status: ext.ChangeModified, Old: []byte("ignored\n"), Hunks: []ext.DiffHunk{{
			OldStart: 40, OldCount: 2, NewStart: 40, NewCount: 2,
			Lines: []ext.DiffLine{{Op: ext.DiffContext, Text: "keep"}, {Op: ext.DiffDelete, Text: "old"}, {Op: ext.DiffAdd, Text: "new"}},
		}}},
		{Path: "img.png", Status: ext.ChangeModified, Binary: true},
		{Path: "b.go", From: "a_old.go", Status: ext.ChangeRenamed, Hunks: []ext.DiffHunk{}},
	}
	v, cmd := ext.NewDiffView(t.Context(), ext.Theme{}, "#1 v1 as sent", files, 0)
	v = drive.Run(v.SetSize(80, 20), cmd)
	for range 4 {
		v = drive.Send(v, nil)
	}
	if out := ansi.Strip(v.View()); !strings.Contains(out, "3 files") || !strings.Contains(out, "+1 −1") {
		t.Errorf("the list:\n%s", out)
	}
	out := ansi.Strip(drive.Press(v, "enter").View())
	for _, want := range []string{"@@ -41,2 +41,2 @@", "-old", "+new", "41", "42"} {
		if !strings.Contains(out, want) {
			t.Errorf("no %q in a.go:\n%s", want, out)
		}
	}
	if strings.Contains(out, "ignored") {
		t.Errorf("its content was diffed:\n%s", out)
	}
	if out := ansi.Strip(drive.Press(v, "down", "enter").View()); !strings.Contains(out, "Binary file not shown.") {
		t.Errorf("img.png:\n%s", out)
	}
	if out := ansi.Strip(drive.Press(v, "down", "down", "enter").View()); !strings.Contains(out, "Renamed without changes.") {
		t.Errorf("b.go:\n%s", out)
	}
}

// TestDiffViewHunksTooLarge checks a file whose hunks are over the size is
// not shown, as its content would not be.
func TestDiffViewHunksTooLarge(t *testing.T) {
	files := []ext.DiffFile{{
		Path:   "big.txt",
		Status: ext.ChangeModified,
		Hunks: []ext.DiffHunk{{
			NewCount: 1,
			Lines:    []ext.DiffLine{{Op: ext.DiffAdd, Text: strings.Repeat("x", 100)}},
		}},
	}}
	v, cmd := ext.NewDiffView(t.Context(), ext.Theme{}, "big", files, 50)
	v = drive.Run(v.SetSize(80, 20), cmd)
	for range 4 {
		v = drive.Send(v, nil)
	}
	if out := ansi.Strip(drive.Press(v, "enter").View()); !strings.Contains(out, "too large") || strings.Contains(out, "xxxx") {
		t.Errorf("big.txt:\n%s", out)
	}
}
