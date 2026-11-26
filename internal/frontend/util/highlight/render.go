// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
)

// Theme turns token types into lipgloss styles for one background. A theme is
// built once and then only read, so it is safe to share across sessions. The
// background color from the palette is intentionally dropped so highlighted
// source keeps the terminal's own background; only the foreground color and
// bold/italic/underline are applied.
type Theme struct {
	styles map[chroma.TokenType]lipgloss.Style
}

var (
	darkTheme  = newTheme(true)
	lightTheme = newTheme(false)
)

// ThemeFor returns the shared theme for the background.
func ThemeFor(dark bool) *Theme {
	if dark {
		return darkTheme
	}
	return lightTheme
}

// newTheme precomputes a lipgloss style for every standard token type from the
// palette, resolving each through Chroma's inheritance (a token without its own
// entry takes its category's or Text's).
func newTheme(dark bool) *Theme {
	style := Style(dark)
	t := &Theme{styles: make(map[chroma.TokenType]lipgloss.Style, len(chroma.StandardTypes))}
	for tt := range chroma.StandardTypes {
		t.styles[tt] = toLipgloss(style.Get(tt))
	}
	return t
}

// toLipgloss converts a Chroma style entry to a lipgloss style, foreground and
// text attributes only.
func toLipgloss(e chroma.StyleEntry) lipgloss.Style {
	s := lipgloss.NewStyle()
	if e.Colour.IsSet() {
		s = s.Foreground(lipgloss.Color(e.Colour.String()))
	}
	if e.Bold == chroma.Yes {
		s = s.Bold(true)
	}
	if e.Italic == chroma.Yes {
		s = s.Italic(true)
	}
	if e.Underline == chroma.Yes {
		s = s.Underline(true)
	}
	return s
}

// Render paints each line of spans into a styled string. Every line opens and
// closes its own styles, so the result stays correct when the viewport shows
// only part of it.
func (t *Theme) Render(lines [][]Span) []string {
	out := make([]string, len(lines))
	for i, spans := range lines {
		var b strings.Builder
		for _, sp := range spans {
			b.WriteString(t.style(sp.Type).Render(sp.Text))
		}
		out[i] = b.String()
	}
	return out
}

// style returns the style for a token type, resolving unknown types up through
// their parents the way Chroma does for lookups.
func (t *Theme) style(tt chroma.TokenType) lipgloss.Style {
	for {
		if s, ok := t.styles[tt]; ok {
			return s
		}
		parent := tt.Parent()
		if parent == tt {
			return lipgloss.NewStyle()
		}
		tt = parent
	}
}
