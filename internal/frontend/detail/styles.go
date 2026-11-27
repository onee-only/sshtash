// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

// styles holds all styling for the detail screen.
type styles struct {
	name       lipgloss.Style // repository name heading, as a banner
	desc       lipgloss.Style // description paragraph
	hash       lipgloss.Style // short commit hash
	subject    lipgloss.Style // commit subject, dimmed
	commitBody lipgloss.Style // expanded commit message body
	commitMore lipgloss.Style // the "…" marker on a collapsed multi-line commit

	refButton   lipgloss.Style // the ref selector in the control row
	tabActive   lipgloss.Style // the selected tab label
	tabInactive lipgloss.Style // an unselected tab label
	tabRule     lipgloss.Style // the underline below the tab bar

	picker        lipgloss.Style // a picker box border (ref list, commit hash)
	pickerBlurred lipgloss.Style // the ref list's border while the hash box has focus
	pickerHeader  lipgloss.Style // "Branches"/"Tags" group headers
	pickerItem    lipgloss.Style // an unselected ref row
	pickerActive  lipgloss.Style // the highlighted ref row

	entryDir  lipgloss.Style // a directory row in the Code tab
	entryFile lipgloss.Style // a file row in the Code tab
	entryDate lipgloss.Style // commit dates in History, fainter than subjects
	cursor    lipgloss.Style // the row cursor marker

	filePath    lipgloss.Style // the open file's path, in place of the tab bar
	lineNumber  lipgloss.Style // the file view's line number gutter
	blameCursor lipgloss.Style // the blame column on the cursor's line

	diffAdd    lipgloss.Style // an added line, and the count of them
	diffDelete lipgloss.Style // a deleted line, and the count of them
	diffHunk   lipgloss.Style // a hunk's "@@" header
	// The escape sequences that open diffAdd, diffDelete and diffHunk, for
	// painting lines without lipgloss (see diffLines).
	diffAddOpen, diffDeleteOpen, diffHunkOpen string

	findHit     lipgloss.Style // a match of the file view's find
	findCurrent lipgloss.Style // the current match
	findLabel   lipgloss.Style // "find" on the path line, as a banner
	findQuery   lipgloss.Style // the query on the path line
	// The escape sequences that open findHit and findCurrent, for painting
	// a match without lipgloss (see paintASCII).
	findHitOpen, findCurrentOpen string

	page widget.PageStyles // the History page indicator

	keys keyhint.Styles // the key hints line
	dim  lipgloss.Style // muted helper text (empty states, errors)
}

// defaultStyles returns the standard styling.
func defaultStyles() styles {
	subtle, accent := palette.Subtle, palette.Accent

	s := styles{
		name: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(palette.Banner).
			Bold(true).
			Padding(0, 1),
		desc: lipgloss.NewStyle().
			Foreground(palette.Text),
		hash: lipgloss.NewStyle().
			Foreground(palette.Yellow),
		subject: lipgloss.NewStyle().
			Foreground(subtle),
		commitBody: lipgloss.NewStyle().
			Foreground(palette.Text),
		commitMore: lipgloss.NewStyle().
			Foreground(subtle).
			Faint(true),

		refButton: lipgloss.NewStyle().
			Foreground(palette.Yellow), // the same as commit hashes in History

		tabActive: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true).
			Padding(0, 2),
		tabInactive: lipgloss.NewStyle().
			Foreground(subtle).
			Padding(0, 2),
		tabRule: lipgloss.NewStyle().
			Foreground(subtle),

		picker: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Padding(0, 1),
		pickerBlurred: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(subtle).
			Padding(0, 1),
		pickerHeader: lipgloss.NewStyle().
			Foreground(palette.Green).
			Bold(true),
		pickerItem: lipgloss.NewStyle().
			Foreground(palette.Text),
		pickerActive: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(accent),

		entryDir: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		entryFile: lipgloss.NewStyle().
			Foreground(palette.Text),
		entryDate: lipgloss.NewStyle().
			Foreground(subtle).
			Faint(true),
		cursor: lipgloss.NewStyle().
			Foreground(accent),

		filePath: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Bold(true),
		lineNumber: lipgloss.NewStyle().
			Foreground(subtle),
		diffAdd: lipgloss.NewStyle().
			Foreground(palette.Green),
		diffDelete: lipgloss.NewStyle().
			Foreground(palette.Red),
		diffHunk: lipgloss.NewStyle().
			Foreground(accent),
		blameCursor: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(accent),

		findHit: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(subtle),
		findCurrent: lipgloss.NewStyle().
			Foreground(palette.Black).
			Background(palette.Yellow).
			Bold(true),
		// A banner like the titles, in blue to tell it from them.
		findLabel: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(palette.Label).
			Bold(true).
			Padding(0, 1),
		findQuery: lipgloss.NewStyle().
			Foreground(palette.Bright),

		page: widget.PageStyles{
			Active:   lipgloss.NewStyle().Foreground(palette.Bright),
			Disabled: lipgloss.NewStyle().Foreground(subtle),
			Number:   lipgloss.NewStyle().Foreground(subtle),
		},

		keys: keyhint.DefaultStyles(),
		dim: lipgloss.NewStyle().
			Foreground(subtle),
	}
	s.findHitOpen, s.findCurrentOpen = sgrOpen(s.findHit), sgrOpen(s.findCurrent)
	s.diffAddOpen, s.diffDeleteOpen, s.diffHunkOpen = sgrOpen(s.diffAdd), sgrOpen(s.diffDelete), sgrOpen(s.diffHunk)
	return s
}

// sgrOpen is the escape sequence style starts its text with.
func sgrOpen(style lipgloss.Style) string {
	open, _, _ := strings.Cut(style.Render("x"), "x")
	return open
}
