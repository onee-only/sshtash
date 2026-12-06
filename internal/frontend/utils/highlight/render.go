// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"image/color"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"
)

// theme maps token types to the escape sequences that paint them for one
// background. It is built once and then only read, so it is shared by every
// session. The palette's background colors are dropped so highlighted source
// keeps the terminal's own background; only the foreground color and
// bold/italic/underline are applied.
type theme struct {
	styles map[chroma.TokenType]sgr
}

// sgr is one token style as escape sequences: open starts it from plain text
// or from a style with only a color, and sw from any style (resetting it
// first). The zero sgr is plain.
type sgr struct {
	open, sw  string
	colored   bool // sets a foreground color
	attrs     bool // sets bold, italic or underline
	underline bool
}

var (
	darkTheme  = newTheme(true)
	lightTheme = newTheme(false)
)

// themeFor returns the shared theme for the background.
func themeFor(dark bool) *theme {
	if dark {
		return darkTheme
	}
	return lightTheme
}

// newTheme precomputes the style of every standard token type from the
// palette, resolving each through Chroma's inheritance (a token without its
// own entry takes its category's or Text's).
func newTheme(dark bool) *theme {
	style := Style(dark)
	t := &theme{styles: make(map[chroma.TokenType]sgr, len(chroma.StandardTypes))}
	for tt := range chroma.StandardTypes {
		t.styles[tt] = toSGR(style.Get(tt))
	}
	return t
}

// toSGR converts a Chroma style entry to escape sequences, foreground and text
// attributes only.
func toSGR(e chroma.StyleEntry) sgr {
	var s ansi.Style
	if e.Colour.IsSet() {
		s = s.ForegroundColor(color.RGBA{
			R: e.Colour.Red(),
			G: e.Colour.Green(),
			B: e.Colour.Blue(),
			A: 0xff,
		})
	}
	if e.Bold == chroma.Yes {
		s = s.Bold()
	}
	if e.Italic == chroma.Yes {
		s = s.Italic(true)
	}
	if e.Underline == chroma.Yes {
		s = s.Underline(true)
	}
	if len(s) == 0 {
		return sgr{}
	}
	return sgr{
		open:      s.String(),
		sw:        append(ansi.Style{}.Reset(), s...).String(),
		colored:   e.Colour.IsSet(),
		attrs:     e.Bold == chroma.Yes || e.Italic == chroma.Yes || e.Underline == chroma.Yes,
		underline: e.Underline == chroma.Yes,
	}
}

// style returns the style for a token type, resolving unknown types up through
// their parents the way Chroma does for lookups.
func (t *theme) style(tt chroma.TokenType) sgr {
	for {
		if s, ok := t.styles[tt]; ok {
			return s
		}
		parent := tt.Parent()
		if parent == tt {
			return sgr{}
		}
		tt = parent
	}
}
