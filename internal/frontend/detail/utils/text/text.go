// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package text lays out text for the detail screen's panes: it splits and
// expands lines, measures and cuts them, and fits blocks of them to a height.
package text

import (
	"strings"
	"time"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// TabWidth is the tab stop width text is expanded to.
const TabWidth = 4

// dateLayout is how commit dates are shown.
const dateLayout = "2006-01-02"

// DateWidth is how wide a date is shown (see Date).
const DateWidth = len(dateLayout)

// Date is t as a commit's date is shown, DateWidth cells wide: a year past
// 9999, or before 0, which a commit may claim, is cut to fit.
func Date(t time.Time) string {
	s := t.Format(dateLayout)
	if len(s) > DateWidth {
		s = s[:DateWidth-1] + "…"
	}
	return s
}

// MinPathWidth is the least of a path that a line cutting it keeps.
const MinPathWidth = 8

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

// Rows cuts line into rows of width cells at most, as a terminal wraps it:
// a character that would cross the edge starts the next row. Its styles
// carry over: each row opens the style in effect where it starts, as one
// sequence, and closes it where it ends; however many sequences made it,
// a row opens it once. It takes one walk over the line, however long. A
// line that fits, or a width below 1, is the one row.
func Rows(line string, width int) []string {
	if width < 1 || ansi.StringWidth(line) <= width {
		return []string{line}
	}
	var (
		rows  []string
		row   strings.Builder
		pen   uv.Style // the style in effect
		cells int
		state byte
	)
	p := ansi.NewParser()
	row.Grow(width)
	for s := line; len(s) > 0; {
		seq, w, n, next := ansi.DecodeSequence(s, state, p)
		state = next
		s = s[n:]
		if w == 0 {
			row.WriteString(seq)
			if isSGR(seq) {
				uv.ReadStyle(p.Params(), &pen)
			}
			continue
		}
		if cells+w > width && cells > 0 {
			open := ""
			if !pen.IsZero() {
				row.WriteString(SGRReset)
				open = pen.String()
			}
			rows = append(rows, row.String())
			row.Reset()
			row.WriteString(open)
			cells = 0
		}
		row.WriteString(seq)
		cells += w
	}
	return append(rows, row.String())
}

// isSGR reports whether seq is an SGR (style) escape sequence.
func isSGR(seq string) bool {
	return len(seq) >= 3 && seq[0] == ansi.ESC && seq[1] == '[' && seq[len(seq)-1] == 'm'
}
