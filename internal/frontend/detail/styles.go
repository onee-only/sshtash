// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/manage"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/picker"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/readme"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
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

	picker picker.Styles

	entryDir  lipgloss.Style // a directory row in the Code tab
	entryFile lipgloss.Style // a file row in the Code tab
	entryDate lipgloss.Style // commit dates in History, fainter than subjects
	cursor    lipgloss.Style // the row cursor marker

	filePath   lipgloss.Style // the open file's path, in place of the tab bar
	lineNumber lipgloss.Style // the file and diff views' line number gutter
	file       file.Styles

	diffAdd    lipgloss.Style // an added line, and the count of them
	diffDelete lipgloss.Style // a deleted line, and the count of them
	diffHunk   lipgloss.Style // a hunk's "@@" header
	diff       diff.Styles

	history history.Styles
	code    code.Styles
	manage  manage.Styles
	readme  readme.Styles

	keys keyhint.Styles // the key hints line
	dim  lipgloss.Style // muted helper text (empty states, errors)
	// notice is a note on the control row: a revision an address named
	// that is not there, a link copied.
	notice lipgloss.Style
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

		notice: lipgloss.NewStyle().
			Foreground(palette.Yellow),

		keys: keyhint.DefaultStyles(),
		dim: lipgloss.NewStyle().
			Foreground(subtle),
	}
	s.file = file.Styles{
		Note:       s.dim,
		Path:       s.filePath,
		Rule:       s.tabRule,
		LineNumber: s.lineNumber,
		BlameCursor: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(accent),
		Hash:   s.hash,
		Author: s.entryFile,
		Date:   s.entryDate,
		FindHit: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(subtle),
		FindCurrent: lipgloss.NewStyle().
			Foreground(palette.Black).
			Background(palette.Yellow).
			Bold(true),
		// A banner like the titles, in blue to tell it from them.
		FindLabel: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(palette.Label).
			Bold(true).
			Padding(0, 1),
		FindQuery: lipgloss.NewStyle().
			Foreground(palette.Bright),
	}
	s.readme = readme.Styles{Note: s.dim}
	s.code = code.Styles{
		Note:   s.dim,
		Cursor: s.cursor,
		Dir:    s.entryDir,
		File:   s.entryFile,
	}
	s.history = history.Styles{
		Note:    s.dim,
		Cursor:  s.cursor,
		Hash:    s.hash,
		Subject: s.subject,
		Date:    s.entryDate,
		Body:    s.commitBody,
		More:    s.commitMore,
		Page: widget.PageStyles{
			Active:   lipgloss.NewStyle().Foreground(palette.Bright),
			Disabled: lipgloss.NewStyle().Foreground(subtle),
			Number:   lipgloss.NewStyle().Foreground(subtle),
		},
	}
	s.picker = picker.Styles{
		Box: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(accent).
			Padding(0, 1),
		BoxBlurred: lipgloss.NewStyle().
			Border(lipgloss.RoundedBorder()).
			BorderForeground(subtle).
			Padding(0, 1),
		Header: lipgloss.NewStyle().
			Foreground(palette.Green).
			Bold(true),
		Item: lipgloss.NewStyle().
			Foreground(palette.Text),
		Active: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(accent),
		Note: s.dim,
	}
	s.manage = manage.Styles{
		Label:   s.dim,
		Value:   lipgloss.NewStyle().Foreground(palette.Bright),
		Note:    s.dim,
		Heading: lipgloss.NewStyle().Foreground(palette.Green).Bold(true),
		Danger:  lipgloss.NewStyle().Foreground(palette.Red).Bold(true),
		Error:   lipgloss.NewStyle().Foreground(palette.Red),
		Form: repoform.Styles{
			Label:   s.dim,
			Focused: lipgloss.NewStyle().Foreground(accent).Bold(true),
			Error:   lipgloss.NewStyle().Foreground(palette.Red),
			Note:    s.dim,
		},
	}
	s.diff = diff.Styles{
		Note:       s.dim,
		Subject:    s.subject,
		Hash:       s.hash,
		Rule:       s.tabRule,
		Path:       s.filePath,
		File:       s.entryFile,
		Renamed:    s.entryDir,
		Cursor:     s.cursor,
		Add:        s.diffAdd,
		Delete:     s.diffDelete,
		Hunk:       s.diffHunk,
		LineNumber: s.lineNumber,
	}
	return s
}
