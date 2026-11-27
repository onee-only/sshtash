// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package footer_test

import (
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/components/footer"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
)

var hints = []keyhint.Binding{
	keyhint.Bind("↑/↓", "move"),
	keyhint.Bind("r", "refresh").Dropped(2),
	keyhint.Bind("o", "sort").Dropped(1),
	keyhint.Bind("esc/q", "back"),
}

// full is hints on one line, as wide as they get.
const full = "↑/↓ move • r refresh • o sort • esc/q back"

func view(m footer.Model, bs ...keyhint.Binding) string {
	return ansi.Strip(m.View(bs...))
}

func TestFits(t *testing.T) {
	m := footer.New(keyhint.DefaultStyles()).SetWidth(ansi.StringWidth(full))
	if got := view(m, hints...); got != full {
		t.Errorf("View = %q, want %q", got, full)
	}
	// Expanded, hints that fit stay on their line, with no "? less".
	if got := view(m.Toggle(), hints...); got != full {
		t.Errorf("expanded View = %q, want %q", got, full)
	}
}

func TestFolds(t *testing.T) {
	m := footer.New(keyhint.DefaultStyles()).SetWidth(ansi.StringWidth(full) - 1)
	if got, want := view(m, hints...), "↑/↓ move • o sort • esc/q back • ? more"; got != want {
		t.Errorf("View = %q, want %q", got, want)
	}
	if m.Expanded() {
		t.Error("a new footer is expanded")
	}

	m = m.Toggle()
	if !m.Expanded() {
		t.Fatal("Toggle left the footer collapsed")
	}
	got := view(m, hints...)
	lines := strings.Split(got, "\n")
	if len(lines) < 2 || !strings.HasSuffix(got, "? less") || !strings.Contains(got, "r refresh") || strings.Contains(got, "? more") {
		t.Errorf("expanded View =\n%s\nwant every hint over several lines, ending with ? less", got)
	}
	for _, l := range lines {
		if w := ansi.StringWidth(l); w > ansi.StringWidth(full)-1 {
			t.Errorf("line %q is %d wide, wider than the footer", l, w)
		}
	}

	if m = m.Toggle(); m.Expanded() || strings.Contains(view(m, hints...), "\n") {
		t.Errorf("toggled twice, expanded %v, View =\n%s\nwant one line", m.Expanded(), view(m, hints...))
	}
}

// TestKeepsHints checks that expanding does not write "? less" into the
// caller's hints.
func TestKeepsHints(t *testing.T) {
	bs := make([]keyhint.Binding, len(hints), len(hints)+1)
	copy(bs, hints)
	m := footer.New(keyhint.DefaultStyles()).SetWidth(10).Toggle()
	m.View(bs...)
	if got := bs[:cap(bs)][len(bs)]; got != (keyhint.Binding{}) {
		t.Errorf("View wrote %+v past the hints", got)
	}
}

// TestNarrowWidth checks that a width below one column is one column: hints
// fold, as narrow as they go, rather than vanish.
func TestNarrowWidth(t *testing.T) {
	m := footer.New(keyhint.DefaultStyles()).SetWidth(0)
	if got, want := view(m, hints...), "↑/↓ move • esc/q back • ? more"; got != want {
		t.Errorf("View = %q, want %q", got, want)
	}
	if got, want := view(footer.New(keyhint.DefaultStyles()), hints...), "↑/↓ move • esc/q back • ? more"; got != want {
		t.Errorf("View before SetWidth = %q, want %q", got, want)
	}
}

// TestHeight checks that Height is how many lines View renders, collapsed and
// expanded, at widths where the hints fit, fold and wrap.
func TestHeight(t *testing.T) {
	for _, width := range []int{1, 10, 20, 30, ansi.StringWidth(full) - 1, ansi.StringWidth(full), 80} {
		m := footer.New(keyhint.DefaultStyles()).SetWidth(width)
		for _, m := range []footer.Model{m, m.Toggle()} {
			if got, want := m.Height(hints...), strings.Count(m.View(hints...), "\n")+1; got != want {
				t.Errorf("width %d, expanded %v: Height = %d, View has %d lines", width, m.Expanded(), got, want)
			}
		}
	}
}
