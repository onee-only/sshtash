// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package footer is the key hints line at the bottom of a screen. It shows
// the hints on one line, leaving out the least useful behind "? more" when
// they do not all fit; expanded, it shows them all, over as many lines as
// they need, ending with "? less".
//
// The screen decides when "?" toggles it, since a text input may want the
// key, and hands it the hints for its state on every View.
package footer

import (
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
)

var (
	more = keyhint.Bind("?", "more")
	less = keyhint.Bind("?", "less")
)

// Model is a footer: its styles, its width and whether it is expanded.
type Model struct {
	styles   keyhint.Styles
	width    int
	expanded bool
}

// New returns a collapsed footer drawn with styles.
func New(styles keyhint.Styles) Model {
	return Model{
		styles: styles,
		width:  1,
	}
}

// SetWidth sets how many columns the footer may take; it is at least 1.
func (m Model) SetWidth(width int) Model {
	m.width = max(width, 1)
	return m
}

// Toggle expands a collapsed footer and collapses an expanded one.
func (m Model) Toggle() Model {
	m.expanded = !m.expanded
	return m
}

// Expanded reports whether the footer shows every hint. It stays expanded
// while the hints happen to fit one line, so it shows them all again when
// they stop fitting.
func (m Model) Expanded() bool { return m.expanded }

// Height is how many lines View renders hints on, without rendering them.
func (m Model) Height(hints ...keyhint.Binding) int {
	if !m.expanded || keyhint.Fits(m.width, hints...) {
		return 1
	}
	return keyhint.Rows(m.width, append(hints[:len(hints):len(hints)], less)...)
}

// View renders hints: on one line, the highest Drop ranks left out behind
// "? more" when they do not all fit, or, expanded and not fitting, all of
// them wrapped, with "? less" at the end.
func (m Model) View(hints ...keyhint.Binding) string {
	line, cut := m.styles.Fit(m.width, more, hints...)
	if cut && m.expanded {
		return m.styles.Wrap(m.width, append(hints[:len(hints):len(hints)], less)...)
	}
	return line
}
