// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package keyhint renders key bindings for footers and help panels, so every
// screen sets keys apart from what they do in the same way: the key in bold
// with the terminal's own foreground (readable on dark and light backgrounds),
// its description in a muted gray, and the separator between bindings fainter
// still.
package keyhint

import (
	"slices"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
)

// Binding is a key (or several, as "↑/k") and what it does.
type Binding struct {
	Key  string
	Desc string
	// Drop orders which bindings Fit leaves out of a line too narrow for
	// them all: larger values go first, and 0 is never left out.
	Drop int
}

// Bind is a Binding of key to desc, never left out by Fit.
func Bind(key, desc string) Binding {
	return Binding{
		Key:  key,
		Desc: desc,
	}
}

// Dropped returns b as left out by Fit at rank n (see Binding.Drop).
func (b Binding) Dropped(n int) Binding {
	b.Drop = n
	return b
}

// sepWidth is the width of the separator Line puts between bindings.
const sepWidth = 3 // " • "

// width is how many columns b takes in a line.
func (b Binding) width() int {
	return ansi.StringWidth(b.Key) + 1 + ansi.StringWidth(b.Desc)
}

// lineWidth is how wide Line renders bs.
func lineWidth(bs []Binding) int {
	w := 0
	for i, b := range bs {
		if i > 0 {
			w += sepWidth
		}
		w += b.width()
	}
	return w
}

// Fit renders bindings on one line at most width columns wide. When they do
// not all fit, it leaves bindings out, the highest Drop first and among equal
// ranks the later ones, until the rest fit with more (the binding that shows
// the full list) at the end. It reports whether any binding was left out.
// Bindings that are never dropped are kept even if they overflow.
func (s Styles) Fit(width int, more Binding, bs ...Binding) (string, bool) {
	if Fits(width, bs...) {
		return s.Line(bs...), false
	}
	keep := slices.Clone(bs)
	for lineWidth(keep)+sepWidth+more.width() > width {
		drop := -1
		for i, b := range keep {
			if b.Drop > 0 && (drop < 0 || b.Drop >= keep[drop].Drop) {
				drop = i
			}
		}
		if drop < 0 {
			break
		}
		keep = slices.Delete(keep, drop, drop+1)
	}
	if len(keep) == len(bs) {
		return s.Line(bs...), false // none could be left out
	}
	return s.Line(append(keep, more)...), true
}

// Fits reports whether bindings fit on one line of at most width columns,
// so Fit leaves none out.
func Fits(width int, bs ...Binding) bool {
	return lineWidth(bs) <= width
}

// Wrap renders bindings as Line does, broken onto as many lines of at most
// width columns as they need. A binding wider than the line gets a line of
// its own.
func (s Styles) Wrap(width int, bs ...Binding) string {
	rows := wrap(width, bs)
	lines := make([]string, len(rows))
	for i, row := range rows {
		lines[i] = s.Line(row...)
	}
	return strings.Join(lines, "\n")
}

// Rows is how many lines Wrap renders bindings on, without rendering them.
func Rows(width int, bs ...Binding) int {
	return len(wrap(width, bs))
}

// wrap breaks bindings into the rows Wrap renders.
func wrap(width int, bs []Binding) [][]Binding {
	var rows [][]Binding
	var row []Binding
	for _, b := range bs {
		if len(row) > 0 && lineWidth(row)+sepWidth+b.width() > width {
			rows = append(rows, row)
			row = nil
		}
		row = append(row, b)
	}
	if len(row) > 0 {
		rows = append(rows, row)
	}
	return rows
}

// Styles is how the parts of a binding are drawn.
type Styles struct {
	Key  lipgloss.Style
	Desc lipgloss.Style
	Sep  lipgloss.Style
}

// DefaultStyles returns the standard key hint styling.
func DefaultStyles() Styles {
	return Styles{
		Key:  lipgloss.NewStyle().Bold(true),
		Desc: lipgloss.NewStyle().Foreground(palette.Subtle),
		Sep:  lipgloss.NewStyle().Foreground(palette.Subtle).Faint(true),
	}
}

// Line renders bindings on one line: "key desc • key desc".
func (s Styles) Line(bs ...Binding) string {
	parts := make([]string, len(bs))
	for i, b := range bs {
		parts[i] = s.Key.Render(b.Key) + " " + s.Desc.Render(b.Desc)
	}
	return strings.Join(parts, s.Sep.Render(" • "))
}

// Column renders bindings one per line, with the keys padded to a common
// width so the descriptions line up.
func (s Styles) Column(bs ...Binding) string {
	w := 0
	for _, b := range bs {
		w = max(w, lipgloss.Width(b.Key))
	}
	lines := make([]string, len(bs))
	for i, b := range bs {
		pad := strings.Repeat(" ", w-lipgloss.Width(b.Key))
		lines[i] = s.Key.Render(b.Key) + pad + "  " + s.Desc.Render(b.Desc)
	}
	return strings.Join(lines, "\n")
}
