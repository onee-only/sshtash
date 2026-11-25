// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
)

// itemStyles bundles the lipgloss styles used to render a single row.
type itemStyles struct {
	base    lipgloss.Style
	title   lipgloss.Style
	created lipgloss.Style
	desc    lipgloss.Style
	updated lipgloss.Style
}

// styles holds all styling for the repo index model. Kept in one place so the
// look can be tweaked (and later themed) without touching render logic.
type styles struct {
	title        lipgloss.Style
	sort         lipgloss.Style
	empty        lipgloss.Style
	keys         keyhint.Styles
	searchLabel  lipgloss.Style
	pageActive   lipgloss.Style
	pageDisabled lipgloss.Style
	pageNumber   lipgloss.Style
	itemNormal   itemStyles
	itemSelected itemStyles
}

// defaultStyles returns the standard styling. Colors use ANSI indices so they
// adapt to the connecting terminal's palette.
func defaultStyles() styles {
	var (
		subtle = lipgloss.Color("8")  // bright black / gray
		accent = lipgloss.Color("12") // blue
		green  = lipgloss.Color("10")
	)

	normal := itemStyles{
		base:    lipgloss.NewStyle().PaddingLeft(2),
		title:   lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		created: lipgloss.NewStyle().Foreground(subtle),
		desc:    lipgloss.NewStyle().Foreground(subtle),
		updated: lipgloss.NewStyle().Foreground(subtle),
	}

	selected := itemStyles{
		base: lipgloss.NewStyle().
			PaddingLeft(1).
			Border(lipgloss.NormalBorder(), false, false, false, true).
			BorderForeground(accent),
		title:   lipgloss.NewStyle().Foreground(accent).Bold(true),
		created: lipgloss.NewStyle().Foreground(subtle),
		desc:    lipgloss.NewStyle().Foreground(lipgloss.Color("7")),
		updated: lipgloss.NewStyle().Foreground(accent),
	}

	return styles{
		title: lipgloss.NewStyle().
			Foreground(green).
			Bold(true),
		sort: lipgloss.NewStyle().
			Foreground(subtle),
		empty: lipgloss.NewStyle().
			Foreground(subtle).
			Padding(1, 2),
		keys: keyhint.DefaultStyles(),
		searchLabel: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		pageActive: lipgloss.NewStyle().
			Foreground(lipgloss.Color("15")), // white: this page move is possible
		pageDisabled: lipgloss.NewStyle().
			Foreground(subtle), // dimmed: no page in that direction
		pageNumber: lipgloss.NewStyle().
			Foreground(subtle),
		itemNormal:   normal,
		itemSelected: selected,
	}
}
