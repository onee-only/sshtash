// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package diff_test

import (
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestStaleFileDiff checks a file's diff asked for before the view was
// opened on another commit is dropped as it arrives, not taken for the
// file at its place in the new list.
func TestStaleFileDiff(t *testing.T) {
	ra, ca := repo(t, git_util.ChangeKinds)
	rb, cb := repo(t, git_util.LinearHistory)
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(100, 20)
	m, cmd := m.Open(ra, ca[0].Hash, "", "")
	m = drive.Run(m, cmd)
	m, late := m.Work()
	if late == nil {
		t.Fatal("no file diffed")
	}

	m, cmd = m.Open(rb, cb[0].Hash, "", "")
	m = drive.Run(m, cmd)
	before := view(m)
	if m, cmd = m.Update(late()); cmd != nil || view(m) != before {
		t.Errorf("the other commit's diff was taken:\n%s\nwas:\n%s", view(m), before)
	}
}

// TestOtherFileDiff checks another file's diff arriving leaves the file
// open as it is: panned, it stays panned.
func TestOtherFileDiff(t *testing.T) {
	r, commits := repo(t, git_util.ChangeKinds)
	m := diff.New(t.Context(), diff.Styles{}, sizes).SetSize(16, 20)
	m, cmd := m.Open(r, commits[0].Hash, "poem.txt", "")
	m = drive.Run(m, cmd)
	m, first := m.Work()
	m = drive.Run(m, first)
	unpanned := view(m)
	if m = drive.Press(m, "l", "l"); view(m) == unpanned {
		t.Fatalf("not panned:\n%s", view(m))
	}
	before := view(m)
	m, other := m.Work()
	if other == nil {
		t.Fatal("no other file diffed")
	}
	if m = drive.Run(m, other); view(m) != before {
		t.Errorf("another file's diff moved the open one:\n%s\nwas:\n%s", view(m), before)
	}
}
