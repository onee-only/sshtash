// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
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

// TestStaleListingDropped changes the sort twice while the first listing is
// still loading: in whichever order the three replies arrive, only the newest
// may show.
func TestStaleListingDropped(t *testing.T) {
	for _, order := range drive.Orders(3) {
		m := New(byOrder)
		m.SetSize(100, 30)
		h := drive.Hold(m, m.Init())
		h.Press("o", "o")
		if h.Len() != 3 {
			t.Fatalf("%d listings loading, want 3", h.Len())
		}
		h.Deliver(order...)
		m = h.Settle()
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "by-created") || strings.Contains(view, "by-update") || strings.Contains(view, "by-name") {
			t.Errorf("replies in order %v: an older listing replaced the newest:\n%s", order, view)
		}
		if m.loading {
			t.Errorf("replies in order %v: still loading after the newest reply", order)
		}
	}
}

// TestLoadingUntilNewest checks the screen keeps loading until the reply to
// its newest listing arrives.
func TestLoadingUntilNewest(t *testing.T) {
	m := New(byOrder)
	m.SetSize(100, 30)
	h := drive.Hold(m, m.Init())
	h.Press("r")
	if h.Deliver(0); !h.Model().loading {
		t.Error("an overtaken reply ended the loading")
	}
	if h.Settle().loading {
		t.Error("still loading after the newest reply")
	}
}

// TestNoOpenWhileLoading checks enter opens nothing while the list is
// loading again, its old items still under the cursor; once it is listed,
// it opens.
func TestNoOpenWhileLoading(t *testing.T) {
	m := New(byOrder)
	m.SetSize(100, 30)
	h := drive.Hold(m, m.Init())
	h.Settle()
	h.Press("r")
	held := h.Len()
	h.Press("enter")
	if h.Len() != held {
		t.Fatalf("enter while loading asked for %v", h.Settle())
	}
	h.Deliver(0)
	h.Press("enter")
	if h.Len() != 1 {
		t.Fatal("enter once listed opened nothing")
	}
}

// hintLines is the last non-blank lines of the view, from the first key hint.
func hintLines(m Model) string {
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
	if f := hintLines(m); !strings.Contains(f, "r refresh") || strings.Contains(f, "?") {
		t.Errorf("wide footer = %q, want every hint and no ?", f)
	}

	m, _ = m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	f := hintLines(m)
	if strings.Contains(f, "refresh") || !strings.Contains(f, ": search") || !strings.Contains(f, "esc/q back • ? more") {
		t.Errorf("narrow footer = %q, want refresh left out behind ? more", f)
	}
	listH := m.listHeight()

	m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	f = hintLines(m)
	if !strings.Contains(f, "r refresh") || !strings.Contains(f, "? less") || strings.Count(f, "\n") == 0 {
		t.Errorf("expanded footer = %q, want every hint over several lines", f)
	}
	if m.listHeight() >= listH {
		t.Errorf("list height %d with help expanded, was %d", m.listHeight(), listH)
	}
	if m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"}); !strings.Contains(hintLines(m), "? more") || m.listHeight() != listH {
		t.Error("second ? did not fold the help back")
	}
}

// TestTags checks the tags of the repositories listed are shown by their
// names, in parentheses, and only theirs.
func TestTags(t *testing.T) {
	two := func(metadata.ListOptions) ([]metadata.Repo, error) {
		return []metadata.Repo{{Name: "copy", Path: "a.git"}, {Name: "own", Path: "b.git"}}, nil
	}
	var asked []metadata.Repo
	m := New(two).WithTags(func(repos []metadata.Repo) map[string][]string {
		asked = repos
		return map[string][]string{"a.git": {"mirror"}}
	})
	m.SetSize(100, 30)
	m = drive.Run(m, m.Init())
	view := ansi.Strip(m.View())
	if len(asked) != 2 || !strings.Contains(view, "copy (mirror)") || strings.Contains(view, "own (mirror)") {
		t.Errorf("asked of %v:\n%s", asked, view)
	}
}
