// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package history

import (
	"context"
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestResetStops checks Reset stops the load in flight and closes its walk:
// what it read is not shown, and nothing more is read for it.
func TestResetStops(t *testing.T) {
	fs := memfs.New()
	b := git_util.LinearHistory(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatal(err)
	}
	m, cmd := New(t.Context(), Styles{}).SetSize(100, 20).Load(r, b.Head().String())
	pager := m.pager
	m = m.Reset()
	if m.pager != nil || m.job != 0 || m.stop != nil {
		t.Errorf("after Reset: pager %v, job %d", m.pager, m.job)
	}
	msg := cmd().(loadedMsg)
	if !errors.Is(msg.err, browse.ErrClosed) && !errors.Is(msg.err, context.Canceled) {
		t.Errorf("the load went on: %+v", msg)
	}
	if _, _, err := pager.Page(t.Context(), 0, 10); !errors.Is(err, browse.ErrClosed) {
		t.Errorf("its pager is open: %v", err)
	}
	if m, _ = m.Update(msg); m.loaded != "" {
		t.Errorf("its reply was shown: %q", m.loaded)
	}
}
