// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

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
