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

	// None to leave out: none is, and more is not offered.
	kept := []Binding{
		Bind("↑/↓", "scroll"),
		Bind("esc", "close"),
	}
	if got, dropped := s.Fit(10, more, kept...); ansi.Strip(got) != "↑/↓ scroll • esc close" || dropped {
		t.Errorf("Fit(10) of bindings never dropped = %q, %v", ansi.Strip(got), dropped)
	}
}

func TestWrap(t *testing.T) {
	got := ansi.Strip(DefaultStyles().Wrap(20, Bind("a", "one"), Bind("b", "two"), Bind("c", "three"), Bind("long-key", "a long description")))
	if want := "a one • b two\nc three\nlong-key a long description"; got != want {
		t.Errorf("Wrap = %q, want %q", got, want)
	}
}

// TestRows checks that Rows counts the lines Wrap renders, and Fits whether
// Line's one line is narrow enough.
func TestRows(t *testing.T) {
	bs := []Binding{Bind("a", "one"), Bind("b", "two"), Bind("c", "three"), Bind("long-key", "a long description")}
	for _, width := range []int{1, 13, 14, 20, 40, 60, 80} {
		want := strings.Count(DefaultStyles().Wrap(width, bs...), "\n") + 1
		if got := Rows(width, bs...); got != want {
			t.Errorf("Rows(%d) = %d, want %d", width, got, want)
		}
		if got, want := Fits(width, bs...), ansi.StringWidth(DefaultStyles().Line(bs...)) <= width; got != want {
			t.Errorf("Fits(%d) = %v, want %v", width, got, want)
		}
	}
	if got := Rows(10); got != 0 {
		t.Errorf("Rows of no bindings = %d, want 0", got)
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
