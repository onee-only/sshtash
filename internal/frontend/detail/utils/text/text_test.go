// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package text

import (
	"fmt"
	"slices"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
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

// TestDate checks a date is DateWidth cells, whatever its year.
func TestDate(t *testing.T) {
	for _, tc := range []struct {
		t    time.Time
		want string
	}{
		{time.Date(2026, 12, 6, 0, 0, 0, 0, time.UTC), "2026-12-06"},
		{time.Date(10000, 1, 1, 0, 0, 0, 0, time.UTC), "10000-01-…"},
		{time.Date(-1, 12, 31, 0, 0, 0, 0, time.UTC), "-0001-12-…"},
	} {
		got := Date(tc.t)
		if got != tc.want || ansi.StringWidth(got) != DateWidth {
			t.Errorf("Date(%v) = %q, want %q, %d cells", tc.t, got, tc.want, DateWidth)
		}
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

// TestRows checks a line is cut at the width, a wide character that would
// cross it moved to the next row, and its styles carried over.
func TestRows(t *testing.T) {
	red, bold := "\x1b[31m", "\x1b[1m"
	for _, c := range []struct {
		name, line string
		width      int
		want       []string
	}{
		{"fits", "abc", 3, []string{"abc"}},
		{"cut", "abcdefg", 3, []string{"abc", "def", "g"}},
		{"wide", "ab한c", 3, []string{"ab", "한c"}},
		{"styles", red + "abcd" + SGRReset + "ef", 3, []string{red + "abc" + SGRReset, red + "d" + SGRReset + "ef"}},
		{"reset", red + "ab" + SGRReset + bold + "cdef", 3, []string{red + "ab" + SGRReset + bold + "c" + SGRReset, bold + "def"}},
		{"no width", "abcdef", 0, []string{"abcdef"}},
	} {
		got := Rows(c.line, c.width)
		if !slices.Equal(got, c.want) {
			t.Errorf("%s: %q, want %q", c.name, got, c.want)
		}
	}
	// The text and the cells are kept, however long the line.
	long := strings.Repeat(red+"x"+SGRReset+"é", 300000)
	rows := Rows(long, 80)
	if ansi.Strip(strings.Join(rows, "")) != ansi.Strip(long) || len(rows) != 600000/80 {
		t.Errorf("%d rows", len(rows))
	}
}

// TestRowsLinear checks a line painted as a highlighter paints it, a
// colour for each word and no reset between, wraps to rows as long as it
// is and a little more: each row opens the style in effect once, not
// every sequence since the line's start.
func TestRowsLinear(t *testing.T) {
	var b strings.Builder
	for i := range 20000 {
		fmt.Fprintf(&b, "\x1b[38;5;%dmword ", i%200+16)
	}
	line := b.String() + SGRReset
	rows := Rows(line, 80)
	out := len(strings.Join(rows, ""))
	if out > 2*len(line) {
		t.Errorf("the rows are %d bytes, of a line of %d", out, len(line))
	}
	if ansi.Strip(strings.Join(rows, "")) != ansi.Strip(line) {
		t.Error("the text is not kept")
	}
	// Each row starts in the colour the one before ended in.
	for i := 1; i < len(rows); i++ {
		prev := rows[i-1]
		last := prev[strings.LastIndex(prev, "\x1b[38;5;"):]
		last = last[:strings.IndexByte(last, 'm')+1]
		if !strings.HasPrefix(rows[i], last) {
			t.Fatalf("row %d starts %q, the row before ending in %q", i, rows[i][:min(len(rows[i]), 16)], last)
		}
	}
}
