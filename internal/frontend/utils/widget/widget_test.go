// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package widget

import (
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

func TestTruncate(t *testing.T) {
	cases := []struct {
		s     string
		width int
		want  string
	}{
		{"hello", 10, "hello"},
		{"hello", 5, "hello"},
		{"hello", 4, "hel…"},
		{"hello", 1, "…"},
		{"hello", 0, ""},
		{"hello", -3, ""},
		{"한글이다", 5, "한글…"}, // wide runes count two cells
	}
	for _, c := range cases {
		if got := Truncate(c.s, c.width); got != c.want {
			t.Errorf("Truncate(%q, %d) = %q, want %q", c.s, c.width, got, c.want)
		}
	}
	styled := lipgloss.NewStyle().Bold(true).Render("hello")
	if got := ansi.Strip(Truncate(styled, 3)); got != "he…" {
		t.Errorf("styled truncate = %q, want he…", got)
	}
}

func TestIndicator(t *testing.T) {
	st := PageStyles{
		Active:   lipgloss.NewStyle().Bold(true),
		Disabled: lipgloss.NewStyle().Faint(true),
	}
	got := st.Indicator(2, true, false)
	if plain := ansi.Strip(got); plain != "< p.3 >" {
		t.Fatalf("Indicator text = %q, want < p.3 >", plain)
	}
	if !strings.HasPrefix(got, st.Active.Render("<")) || !strings.HasSuffix(got, st.Disabled.Render(">")) {
		t.Errorf("arrows styled wrong: %q", got)
	}
}

func TestFollow(t *testing.T) {
	for _, tc := range []struct {
		offset, start, end, total, height, want int
	}{
		{0, 3, 3, 20, 5, 0},     // in view: stays
		{0, 7, 7, 20, 5, 3},     // below: scrolls just enough
		{10, 4, 4, 20, 5, 4},    // above: scrolls up to it
		{0, 6, 12, 20, 4, 6},    // a block taller than the window: its top
		{18, 19, 19, 20, 5, 15}, // never past the end
		{3, 0, 0, 2, 5, 0},      // fewer lines than the window
		{0, 2, 2, 10, 0, 2},     // a window of no height is one line
	} {
		if got := Follow(tc.offset, tc.start, tc.end, tc.total, tc.height); got != tc.want {
			t.Errorf("Follow(%d, %d, %d, %d, %d) = %d, want %d", tc.offset, tc.start, tc.end, tc.total, tc.height, got, tc.want)
		}
	}
}
