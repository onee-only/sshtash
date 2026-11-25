// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
)

// styles holds all styling for the detail screen. Colors use ANSI indices so
// they adapt to the connecting terminal's palette.
type styles struct {
	name       lipgloss.Style // repository name heading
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

	filePath   lipgloss.Style // the open file's path, in place of the tab bar
	lineNumber lipgloss.Style // the file view's line number gutter

	pageActive   lipgloss.Style // a History page arrow that can be followed
	pageDisabled lipgloss.Style // a History page arrow with no page that way

	keys keyhint.Styles // the key hints line
	dim  lipgloss.Style // muted helper text (empty states, errors)
}

// defaultStyles returns the standard styling.
func defaultStyles() styles {
	var (
		subtle = lipgloss.Color("8")  // bright black / gray
		white  = lipgloss.Color("15") // bright white
		accent = lipgloss.Color("12") // blue
		green  = lipgloss.Color("10")
		yellow = lipgloss.Color("11")
	)

	return styles{
		name: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		desc: lipgloss.NewStyle().
			Foreground(lipgloss.Color("7")),
		hash: lipgloss.NewStyle().
			Foreground(yellow),
		subject: lipgloss.NewStyle().
			Foreground(subtle),
		commitBody: lipgloss.NewStyle().
			Foreground(lipgloss.Color("7")),
		commitMore: lipgloss.NewStyle().
			Foreground(subtle).
			Faint(true),

		refButton: lipgloss.NewStyle().
			Foreground(yellow), // the same as commit hashes in History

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
			Foreground(green).
			Bold(true),
		pickerItem: lipgloss.NewStyle().
			Foreground(lipgloss.Color("7")),
		pickerActive: lipgloss.NewStyle().
			Foreground(white).
			Background(accent),

		entryDir: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		entryFile: lipgloss.NewStyle().
			Foreground(lipgloss.Color("7")),
		entryDate: lipgloss.NewStyle().
			Foreground(subtle).
			Faint(true),
		cursor: lipgloss.NewStyle().
			Foreground(accent),

		filePath: lipgloss.NewStyle().
			Foreground(white).
			Bold(true),
		lineNumber: lipgloss.NewStyle().
			Foreground(subtle),

		pageActive: lipgloss.NewStyle().
			Foreground(white),
		pageDisabled: lipgloss.NewStyle().
			Foreground(subtle),

		keys: keyhint.DefaultStyles(),
		dim: lipgloss.NewStyle().
			Foreground(subtle),
	}
}
