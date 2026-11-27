// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/metadata"
)

// byOrder answers each listing with one repository named after its order.
func byOrder(opts metadata.ListOptions) ([]metadata.Repo, error) {
	name := map[metadata.OrderBy]string{
		metadata.OrderByUpdate:  "by-update",
		metadata.OrderByCreated: "by-created",
		metadata.OrderByName:    "by-name",
	}[opts.OrderBy]
	return []metadata.Repo{{Name: name, Path: name}}, nil
}

// TestStaleListingDropped changes the sort while the first listing is still
// loading, and delivers the replies out of order: only the newest may show.
func TestStaleListingDropped(t *testing.T) {
	m := New(byOrder)
	m.SetSize(100, 30)
	first := m.Init()
	m, second := m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	m, third := m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})

	m, _ = m.Update(third())
	m, _ = m.Update(first())
	m, _ = m.Update(second())
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "by-created") || strings.Contains(view, "by-update") {
		t.Errorf("an older listing replaced the newest:\n%s", view)
	}
	if m.loading {
		t.Error("still loading after the newest reply")
	}
}

// TestLoadingUntilNewest checks the screen keeps loading until the reply to
// its newest listing arrives.
func TestLoadingUntilNewest(t *testing.T) {
	m := New(byOrder)
	m.SetSize(100, 30)
	first := m.Init()
	m, _ = m.Update(tea.KeyPressMsg{Code: 'r', Text: "r"})
	if m, _ = m.Update(first()); !m.loading {
		t.Error("an overtaken reply ended the loading")
	}
}

// footer is the last non-blank lines of the view, from the first key hint.
func footer(m Model) string {
	view := strings.TrimRight(ansi.Strip(m.View()), " \n")
	i := strings.LastIndex(view, "↑/↓ move")
	if i < 0 {
		return ""
	}
	return view[strings.LastIndex(view[:i], "\n")+1:]
}

// TestFooterFitsAndExpands checks hints too long for the line are left out
// behind "? more", least useful first, and ? shows them all.
func TestFooterFitsAndExpands(t *testing.T) {
	m := New(byOrder)
	m.SetSize(100, 30)
	m, _ = m.Update(m.Init()())
	if f := footer(m); !strings.Contains(f, "r refresh") || strings.Contains(f, "?") {
		t.Errorf("wide footer = %q, want every hint and no ?", f)
	}

	m, _ = m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	f := footer(m)
	if strings.Contains(f, "refresh") || !strings.Contains(f, ": search") || !strings.Contains(f, "esc/q back • ? more") {
		t.Errorf("narrow footer = %q, want refresh left out behind ? more", f)
	}
	listH := m.listHeight()

	m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	f = footer(m)
	if !strings.Contains(f, "r refresh") || !strings.Contains(f, "? less") || strings.Count(f, "\n") == 0 {
		t.Errorf("expanded footer = %q, want every hint over several lines", f)
	}
	if m.listHeight() >= listH {
		t.Errorf("list height %d with help expanded, was %d", m.listHeight(), listH)
	}
	if m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"}); !strings.Contains(footer(m), "? more") || m.listHeight() != listH {
		t.Error("second ? did not fold the help back")
	}
}
