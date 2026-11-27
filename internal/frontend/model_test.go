// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package frontend

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	"github.com/onee-only/sshtash/tests/utils/stub"
)

// openStub builds the root model over the stub catalog, sized 100×30, and
// runs it past the hello screen to the repository index.
func openStub(t *testing.T) Model {
	t.Helper()
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatalf("stub: %v", err)
	}
	m := New(Options{
		Context: t.Context(),
		Repos:   metadata.NewService(store),
		Open:    func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Run(tea.Model(m), m.Init())
	tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
	tm = drive.Press(tm, "enter")
	if m = tm.(Model); m.screen != screenIndex {
		t.Fatalf("screen %d after enter, want the index", m.screen)
	}
	return m
}

func plain(m tea.Model) string { return ansi.Strip(m.View().Content) }

// TestResizeReachesDetail opens a repository and resizes the terminal: the
// detail screen must be laid out at the new size.
func TestResizeReachesDetail(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "enter").(Model)
	if m.screen != screenDetail {
		t.Fatalf("screen %d after enter on the index, want detail", m.screen)
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 40}, {Width: 80, Height: 24}} {
		m = drive.Send(tea.Model(m), size).(Model)
		if lines := strings.Split(m.View().Content, "\n"); len(lines) != size.Height {
			t.Errorf("at %dx%d the detail screen has %d lines", size.Width, size.Height, len(lines))
		}
	}
}

// TestBackLeavesDetail checks q on the detail screen returns to the index
// rather than quitting.
func TestBackLeavesDetail(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "enter", "q").(Model)
	if m.screen != screenIndex || !strings.Contains(plain(m), "Repositories") {
		t.Fatalf("after q: screen %d, want the index:\n%s", m.screen, plain(m))
	}
}

// TestEscAndQStepBack checks esc and q go a step back from the index to the
// hello screen, and from the hello screen out, but are text while the index
// takes search input.
func TestEscAndQStepBack(t *testing.T) {
	for _, key := range []string{"esc", "q"} {
		m := drive.Press(tea.Model(openStub(t)), key).(Model)
		if m.screen != screenHello {
			t.Fatalf("%s on the index: screen %d, want hello", key, m.screen)
		}
		if _, cmd := m.Update(drive.Key(key)); cmd == nil || cmd() != tea.Quit() {
			t.Errorf("%s on the hello screen did not quit", key)
		}
		if m = drive.Press(tea.Model(m), "enter").(Model); m.screen != screenIndex {
			t.Errorf("enter after %s: screen %d, want the index again", key, m.screen)
		}
	}

	m := drive.Press(tea.Model(openStub(t)), ":", "q").(Model)
	if m.screen != screenIndex || !m.index.IsFiltering() {
		t.Errorf("q while searching: screen %d, filtering %v; want it typed", m.screen, m.index.IsFiltering())
	}
	if m = drive.Press(tea.Model(m), "esc").(Model); m.screen != screenIndex || m.index.IsFiltering() {
		t.Errorf("esc while searching: screen %d, filtering %v; want the search closed", m.screen, m.index.IsFiltering())
	}
}
