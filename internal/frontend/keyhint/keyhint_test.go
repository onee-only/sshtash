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

func TestFit(t *testing.T) {
	s := DefaultStyles()
	more := Bind("?", "more")
	bs := []Binding{
		Bind("↑/↓", "scroll"),
		Bind("g/G", "top/bottom").Dropped(2),
		Bind("w", "wrap").Dropped(1),
		Bind("c", "copy remote").Dropped(2),
		Bind("esc", "close"),
	}
	full := "↑/↓ scroll • g/G top/bottom • w wrap • c copy remote • esc close"

	for _, c := range []struct {
		width   int
		want    string
		dropped bool
	}{
		{len([]rune(full)), full, false},
		// The later of the two rank-2 bindings goes first.
		{len([]rune(full)) - 1, "↑/↓ scroll • g/G top/bottom • w wrap • esc close • ? more", true},
		{40, "↑/↓ scroll • w wrap • esc close • ? more", true},
		// Bindings never dropped stay, even past the width.
		{10, "↑/↓ scroll • esc close • ? more", true},
	} {
		got, dropped := s.Fit(c.width, more, bs...)
		if got := ansi.Strip(got); got != c.want || dropped != c.dropped {
			t.Errorf("Fit(%d) = %q, %v; want %q, %v", c.width, got, dropped, c.want, c.dropped)
		}
	}
}

func TestWrap(t *testing.T) {
	got := ansi.Strip(DefaultStyles().Wrap(20, Bind("a", "one"), Bind("b", "two"), Bind("c", "three"), Bind("long-key", "a long description")))
	if want := "a one • b two\nc three\nlong-key a long description"; got != want {
		t.Errorf("Wrap = %q, want %q", got, want)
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
