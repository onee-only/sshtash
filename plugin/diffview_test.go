// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// TestDiffView checks a DiffView lists files that are no commit's, shows
// one's diff, is compared with nothing else, and steps back out.
func TestDiffView(t *testing.T) {
	files := []plugin.DiffFile{
		{Path: "a.txt", Status: plugin.ChangeModified, Old: []byte("one\ntwo\n"), New: []byte("one\nTWO\n")},
		{Path: "new.txt", Status: plugin.ChangeAdded, New: []byte("hello\n")},
		{Path: "b.txt", From: "old.txt", Status: plugin.ChangeRenamed, Old: []byte("x\n"), New: []byte("x\n")},
	}
	v, cmd := plugin.NewDiffView(t.Context(), plugin.Theme{}, "#3 v2 on main", files)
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
	if !v.Open() || !strings.Contains(ansi.Strip(v.View()), "#3 v2 on main") {
		t.Error("b compared it with something else")
	}
	v = drive.Press(v, "enter")
	if out := ansi.Strip(v.View()); !strings.Contains(out, "-two") || !strings.Contains(out, "+TWO") {
		t.Errorf("a.txt:\n%s", out)
	}
	if v = drive.Press(v, "esc"); !v.Open() {
		t.Fatal("esc from a file closed the view")
	}
	if v = drive.Press(v, "esc"); v.Open() {
		t.Error("esc from the list did not close it")
	}
	if a, d := plugin.DiffCount([]byte("a\nb\n"), []byte("a\nc\nd\n"), 0); a != 2 || d != 1 {
		t.Errorf("DiffCount %d %d", a, d)
	}
}
