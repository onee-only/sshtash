// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package keyhint

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestLine(t *testing.T) {
	got := ansi.Strip(DefaultStyles().Line(Bind("tab", "switch"), Bind("esc", "back")))
	if want := "tab switch • esc back"; got != want {
		t.Errorf("Line = %q, want %q", got, want)
	}
}

// TestKeyStyledApart checks that keys and descriptions are drawn with
// different styles.
func TestKeyStyledApart(t *testing.T) {
	wrap := func(l, r string) lipgloss.Style {
		return lipgloss.NewStyle().Transform(func(s string) string { return l + s + r })
	}
	s := Styles{Key: wrap("[", "]"), Desc: wrap("(", ")"), Sep: wrap("<", ">")}
	if got, want := s.Line(Bind("a", "b"), Bind("c", "d")), "[a] (b)< • >[c] (d)"; got != want {
		t.Errorf("Line = %q, want %q", got, want)
	}
}

func TestColumnAlignsDescriptions(t *testing.T) {
	out := ansi.Strip(DefaultStyles().Column(Bind("o", "sort"), Bind("enter/space", "open")))
	lines := strings.Split(out, "\n")
	if len(lines) != 2 {
		t.Fatalf("Column = %q, want two lines", out)
	}
	if a, b := strings.Index(lines[0], "sort"), strings.Index(lines[1], "open"); a != b {
		t.Errorf("descriptions start at %d and %d:\n%s", a, b, out)
	}
}
