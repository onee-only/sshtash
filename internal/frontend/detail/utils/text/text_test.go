// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package text

import (
	"strings"
	"testing"
)

func TestTruncateLeft(t *testing.T) {
	for _, c := range []struct {
		s     string
		width int
		want  string
	}{
		{"/a/b.go", 7, "/a/b.go"},
		{"/a/b.go", 6, "…/b.go"},
		{"/한글/b.go", 7, "…/b.go"},
		{"/a/b.go", 0, ""},
		{"/a/b.go", 1, "…"},
	} {
		if got := TruncateLeft(c.s, c.width); got != c.want {
			t.Errorf("TruncateLeft(%q, %d) = %q, want %q", c.s, c.width, got, c.want)
		}
	}
}

// TestExpandTabs checks tabs stop every TabWidth display cells, counting
// wide characters as two.
func TestExpandTabs(t *testing.T) {
	cases := map[string]string{
		"no tabs":  "no tabs",
		"\tx":      "    x",
		"ab\tx":    "ab  x",
		"abcd\tx":  "abcd    x",
		"a\tb\tc":  "a   b   c",
		"한\tx":     "한  x", // two cells wide
		"\t\t":     "        ",
		"x\t":      "x   ",
		"日本\t語\tx": "日本    語  x",
	}
	for in, want := range cases {
		if got := ExpandTabs(in); got != want {
			t.Errorf("ExpandTabs(%q) = %q, want %q", in, got, want)
		}
	}
}

func TestLines(t *testing.T) {
	got := Lines("a\tb\r\nc\n")
	if strings.Join(got, "|") != "a   b|c" {
		t.Errorf("Lines = %q, want a final newline dropped, CR dropped and the tab expanded", got)
	}
	if got := Lines(""); len(got) != 1 || got[0] != "" {
		t.Errorf("Lines(\"\") = %q, want one empty line", got)
	}
}

func TestWidest(t *testing.T) {
	if got := Widest([]string{"ab", "日本", "abcd", "d"}); got != 1 {
		t.Errorf("Widest = %d, want the first of the widest (日本 is as wide as abcd)", got)
	}
	if got := Widest([]string{"ab", "日本語"}); got != 1 {
		t.Errorf("Widest = %d, want the wide characters' line", got)
	}
}

func TestWindowAndFit(t *testing.T) {
	lines := []string{"a", "b", "c"}
	if got := strings.Join(Window(lines, 1, 4), "|"); got != "b|c||" {
		t.Errorf("Window = %q, want padded to 4 from b", got)
	}
	if got := strings.Join(Window(lines, 9, 0), "|"); got != "" {
		t.Errorf("Window past the end = %q, want one blank line", got)
	}
	if got := Fit("a\nb\nc", 2); got != "a\nb" {
		t.Errorf("Fit cut = %q", got)
	}
	if got := Fit("a", 3); got != "a\n\n" {
		t.Errorf("Fit padded = %q", got)
	}
}
