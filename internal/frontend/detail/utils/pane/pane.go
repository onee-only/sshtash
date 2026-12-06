// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package pane holds what the detail screen's scrolling panes (the file and
// the diff) share about their viewports.
package pane

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
)

// HorizontalStep is how many columns one sideways scroll moves.
const HorizontalStep = 6

// SidePad is what to append to the widest line so the viewport can scroll to
// its end: the viewport stops sideways scrolling once the widest line's end
// reaches the viewport's right edge less the gutter's width, which hides the
// last cells of the line. Wrapped lines need none.
func SidePad(vp *viewport.Model, wrap bool) string {
	if wrap || vp.LeftGutterFunc == nil {
		return ""
	}
	return strings.Repeat(" ", ansi.StringWidth(vp.LeftGutterFunc(viewport.GutterContext{})))
}

// Clear has vp show what it is given next as it is: no gutter, no
// wrapping, no scrolling sideways, from its left edge.
func Clear(vp *viewport.Model) {
	vp.LeftGutterFunc = viewport.NoGutter
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.SetXOffset(0)
}

// Code has vp show lines of code (see SetLines) beside gutter, scrolled
// sideways unless they are wrapped; it returns what to append to the widest
// of them so that its end can be scrolled to (see SidePad).
func Code(vp *viewport.Model, gutter viewport.GutterFunc, wrap bool) (pad string) {
	vp.LeftGutterFunc = gutter
	if !wrap {
		vp.SetHorizontalStep(HorizontalStep)
	}
	return SidePad(vp, wrap)
}

// Rows is where the lines SetLines gave the viewport are: Starts holds the
// row each line starts on, and Total how many rows there are. Without
// wrapping, a line is its row.
type Rows struct {
	Starts []int
	Total  int
	lineOf []int32 // each row's line, when wrapped
	lines  int

	// The rows the viewport holds, and how wide they were cut, when
	// wrapped: Repaint changes them in place.
	rows  []string
	width int
}

// Repaint has the viewport show line, painted otherwise than it was but as
// wide, as line i, and reports whether it does: wrapped, the rows it is cut
// to replace those of the line, if they are as many; else nothing is
// changed. Without wrapping, the viewport holds the lines themselves,
// which the caller changes in place.
func (r Rows) Repaint(i int, line string) bool {
	if r.Starts == nil {
		return true
	}
	rows := text.Rows(line, r.width)
	if len(rows) != r.Height(i) {
		return false
	}
	copy(r.rows[r.Starts[i]:], rows)
	return true
}

// Row is the row line i starts on.
func (r Rows) Row(i int) int {
	if r.Starts == nil {
		return i
	}
	return r.Starts[i]
}

// Height is how many rows line i takes.
func (r Rows) Height(i int) int {
	switch {
	case r.Starts == nil:
		return 1
	case i+1 < len(r.Starts):
		return r.Starts[i+1] - r.Starts[i]
	}
	return r.Total - r.Starts[i]
}

// Gutter is gutter, a gutter of lines, as one of the rows: it is asked about
// the line a row is of, a continuation row Soft. Set it as the viewport's
// gutter in place of gutter, which SetLines does.
func (r Rows) Gutter(gutter viewport.GutterFunc) viewport.GutterFunc {
	if r.Starts == nil || gutter == nil {
		return gutter
	}
	return func(c viewport.GutterContext) string {
		if c.Index >= 0 && c.Index < len(r.lineOf) {
			line := int(r.lineOf[c.Index])
			c.Soft = c.Index > r.Starts[line]
			c.Index = line
		}
		c.TotalLines = r.lines
		return gutter(c)
	}
}

// SetLines sets vp's content to lines, cut into rows that fit beside the
// gutter when wrap is set. The viewport's own wrapping cuts each long line
// anew, from its start, for every row of it, every time it is drawn; these
// are cut once (see text.Rows). The gutter, set before, is still asked about
// lines (see Rows.Gutter).
func SetLines(vp *viewport.Model, lines []string, wrap bool) Rows {
	vp.SoftWrap = false
	if !wrap {
		vp.SetContentLines(lines)
		return Rows{Total: len(lines)}
	}
	gutter := vp.LeftGutterFunc
	if gutter == nil {
		gutter = viewport.NoGutter
	}
	width := max(vp.Width()-ansi.StringWidth(gutter(viewport.GutterContext{})), 1)
	r := Rows{
		Starts: make([]int, len(lines)),
		lines:  len(lines),
		width:  width,
	}
	var rows []string
	for i, l := range lines {
		r.Starts[i] = len(rows)
		for _, row := range text.Rows(l, width) {
			rows = append(rows, row)
			r.lineOf = append(r.lineOf, int32(i)) //nolint:gosec // as many lines as a file has
		}
	}
	r.Total, r.rows = len(rows), rows
	vp.LeftGutterFunc = r.Gutter(gutter)
	vp.SetContentLines(rows)
	return r
}

// ScrollKey scrolls vp for the scrolling keys the file and diff views share,
// reporting whether key was one of them.
func ScrollKey(vp *viewport.Model, key string) bool {
	switch key {
	case "left", "h":
		vp.ScrollLeft(HorizontalStep)
	case "right", "l":
		vp.ScrollRight(HorizontalStep)
	default:
		return ScrollVertical(vp, key)
	}
	return true
}

// ScrollVertical scrolls vp up and down alone, for the keys ScrollKey does,
// reporting whether key was one of them: for what is wrapped to the
// screen, which there is no scrolling sideways in.
func ScrollVertical(vp *viewport.Model, key string) bool {
	switch key {
	case "up", "k":
		vp.ScrollUp(1)
	case "down", "j":
		vp.ScrollDown(1)
	case "pgup":
		vp.PageUp()
	case "pgdown":
		vp.PageDown()
	case "ctrl+u":
		vp.HalfPageUp()
	case "ctrl+d":
		vp.HalfPageDown()
	case "g", "home":
		vp.GotoTop()
	case "G", "end":
		vp.GotoBottom()
	default:
		return false
	}
	return true
}
