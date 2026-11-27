// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

// itemStyles bundles the lipgloss styles used to render a single row.
type itemStyles struct {
	base    lipgloss.Style
	title   lipgloss.Style
	created lipgloss.Style
	desc    lipgloss.Style
	updated lipgloss.Style
}

// styles holds all styling for the repo index model.
type styles struct {
	title        lipgloss.Style
	sort         lipgloss.Style
	empty        lipgloss.Style
	keys         keyhint.Styles
	searchLabel  lipgloss.Style
	notice       lipgloss.Style
	form         repoform.Styles
	formTitle    lipgloss.Style
	page         widget.PageStyles
	itemNormal   itemStyles
	itemSelected itemStyles
}

// defaultStyles returns the standard styling.
func defaultStyles() styles {
	subtle, accent := palette.Subtle, palette.Accent

	normal := itemStyles{
		base:    lipgloss.NewStyle().PaddingLeft(2),
		title:   lipgloss.NewStyle().Foreground(palette.Bright),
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
		desc:    lipgloss.NewStyle().Foreground(palette.Text),
		updated: lipgloss.NewStyle().Foreground(accent),
	}

	return styles{
		title: lipgloss.NewStyle().
			Foreground(palette.Bright).
			Background(palette.Banner).
			Bold(true).
			Padding(0, 1),
		sort: lipgloss.NewStyle().
			Foreground(subtle),
		empty: lipgloss.NewStyle().
			Foreground(subtle).
			Padding(1, 2),
		keys: keyhint.DefaultStyles(),
		searchLabel: lipgloss.NewStyle().
			Foreground(accent).
			Bold(true),
		notice: lipgloss.NewStyle().Foreground(subtle),
		form: repoform.Styles{
			Label:   lipgloss.NewStyle().Foreground(subtle),
			Focused: lipgloss.NewStyle().Foreground(accent).Bold(true),
			Error:   lipgloss.NewStyle().Foreground(palette.Red),
			Note:    lipgloss.NewStyle().Foreground(subtle),
		},
		formTitle: lipgloss.NewStyle().Foreground(palette.Bright).Bold(true),
		page: widget.PageStyles{
			Active:   lipgloss.NewStyle().Foreground(palette.Bright),
			Disabled: lipgloss.NewStyle().Foreground(subtle),
			Number:   lipgloss.NewStyle().Foreground(subtle),
		},
		itemNormal:   normal,
		itemSelected: selected,
	}
}
