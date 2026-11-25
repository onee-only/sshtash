// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// leaves reports whether pressing key asks the parent to go back to the list.
func leaves(m Model, key string) bool {
	_, cmd := m.Update(keyPress(key))
	if cmd == nil {
		return false
	}
	_, ok := cmd().(BackMsg)
	return ok
}

func newLinearModel(t *testing.T, configure ...func(*Model)) Model {
	t.Helper()
	return newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "linear", Path: "repo"}, configure...)
}

// TestControlRowNotesRefKind checks the note after the ref name: the kind and
// the commit a branch is pinned to.
func TestControlRowNotesRefKind(t *testing.T) {
	m := newLinearModel(t)
	want := m.ref.Name + " (branch -> " + shortHash(m.rev) + ")  print greeting"
	if row := lineWith(m, "(branch"); !strings.HasPrefix(row, want) {
		t.Errorf("control row = %q, want it to start with %q", row, want)
	}
}

// TestQLeaves checks that q goes back to the list, from the picker too.
func TestQLeaves(t *testing.T) {
	m := newLinearModel(t)
	if !leaves(m, "q") {
		t.Error("q does not leave the screen")
	}
	if !leaves(press(m, "b"), "q") {
		t.Error("q in the picker does not leave the screen")
	}
}
