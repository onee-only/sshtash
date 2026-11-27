// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package pane holds what the detail screen's scrolling panes (the file and
// the diff) share about their viewports.
package pane

import (
	"strings"

	"charm.land/bubbles/v2/viewport"
	"github.com/charmbracelet/x/ansi"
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

// ScrollKey scrolls vp for the scrolling keys the file and diff views share,
// reporting whether key was one of them.
func ScrollKey(vp *viewport.Model, key string) bool {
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
	case "left", "h":
		vp.ScrollLeft(HorizontalStep)
	case "right", "l":
		vp.ScrollRight(HorizontalStep)
	default:
		return false
	}
	return true
}
