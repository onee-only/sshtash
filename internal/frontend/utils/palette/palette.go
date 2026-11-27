// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package palette names the colors the screens are styled with. They are ANSI
// palette indices rather than fixed colors, so they follow the connecting
// terminal's own theme.
package palette

import "charm.land/lipgloss/v2"

var (
	Subtle = lipgloss.Color("8")  // bright black: secondary text, rules, hints
	Text   = lipgloss.Color("7")  // white: body text
	Bright = lipgloss.Color("15") // bright white: emphasis
	Accent = lipgloss.Color("12") // bright blue: selection and focus
	Green  = lipgloss.Color("10") // bright green: headings
	Yellow = lipgloss.Color("11") // bright yellow: refs and commit hashes
	Red    = lipgloss.Color("9")  // bright red: warnings
	Banner = lipgloss.Color("2")  // green: the background of title banners
	Label  = lipgloss.Color("4")  // blue: the background of labels set as banners
	Black  = lipgloss.Color("0")  // black: text on a bright background
)
