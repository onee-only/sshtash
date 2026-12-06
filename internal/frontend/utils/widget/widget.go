// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package widget holds small rendering and moving helpers shared by the
// screens.
package widget

import (
	"fmt"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"
)

// Truncate shortens s, which may carry ANSI styling, to at most width cells,
// marking a cut with "…". A non-positive width yields "".
func Truncate(s string, width int) string {
	return ansi.Truncate(s, width, "…")
}

// PageStyles is how a page indicator is drawn.
type PageStyles struct {
	Active   lipgloss.Style // an arrow with a page that way
	Disabled lipgloss.Style // an arrow with no page that way
	Number   lipgloss.Style // the page number
}

// Indicator is "< p.N >" for the 0-based page, each arrow drawn Active when
// there is a page that way (prev, next) and Disabled when there is not.
func (s PageStyles) Indicator(page int, prev, next bool) string {
	arrow := func(a string, ok bool) string {
		if ok {
			return s.Active.Render(a)
		}
		return s.Disabled.Render(a)
	}
	return arrow("<", prev) + " " + s.Number.Render(fmt.Sprintf("p.%d", page+1)) + " " + arrow(">", next)
}
