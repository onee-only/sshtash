// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package text lays out text for the detail screen's panes: it splits and
// expands lines, measures and cuts them, and fits blocks of them to a height.
package text

import (
	"strconv"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
)

// TabWidth is the tab stop width text is expanded to.
const TabWidth = 4

// DateLayout is how commit dates are shown.
const DateLayout = "2006-01-02"

// MinPathWidth is the least of a path that a line cutting it keeps.
const MinPathWidth = 8

// TooLarge says how large is too large to display (browse.MaxBlobSize).
var TooLarge = "over " + strconv.Itoa(browse.MaxBlobSize>>20) + " MiB"

// Lines splits text into lines for display: a final newline does not
// start another line, CRLF endings lose their CR, and tabs are expanded.
func Lines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = ExpandTabs(strings.TrimSuffix(l, "\r"))
	}
	return lines
}

// ExpandTabs replaces each tab with spaces up to the next tab stop, measuring
// the text between tabs in display cells.
func ExpandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for {
		seg, rest, tab := strings.Cut(s, "\t")
		b.WriteString(seg)
		col += ansi.StringWidth(seg)
		if !tab {
			return b.String()
		}
		n := TabWidth - col%TabWidth
		b.WriteString(strings.Repeat(" ", n))
		col += n
		s = rest
	}
}

// Widest is the index of the widest of lines, the first of equals.
func Widest(lines []string) int {
	widest, most := 0, -1
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > most {
			widest, most = i, w
		}
	}
	return widest
}

// TruncateLeft shortens s to at most width cells by cutting its start,
// marked "…". A wide character cut in half goes whole.
func TruncateLeft(s string, width int) string {
	w := ansi.StringWidth(s)
	switch {
	case w <= width:
		return s
	case width < 1:
		return ""
	}
	for n := w - width + 1; ; n++ {
		if rest := ansi.TruncateLeft(s, n, ""); ansi.StringWidth(rest) < width {
			return "…" + rest
		}
	}
}

// Window returns exactly height lines from lines starting at offset, padding
// with blank lines when fewer remain.
func Window(lines []string, offset, height int) []string {
	height = max(height, 1)
	offset = max(min(offset, len(lines)), 0)
	end := min(offset+height, len(lines))
	out := make([]string, 0, height)
	out = append(out, lines[offset:end]...)
	for len(out) < height {
		out = append(out, "")
	}
	return out
}

// Fit pads or truncates s to exactly height lines.
func Fit(s string, height int) string {
	height = max(height, 1)
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}

// SGRReset ends a line painted with SGROpen.
const SGRReset = "\x1b[m"

// SGROpen is the escape sequence that opens style, to paint many lines with
// it more cheaply than rendering each through lipgloss.
func SGROpen(style lipgloss.Style) string {
	open, _, _ := strings.Cut(style.Render("x"), "x")
	return open
}
