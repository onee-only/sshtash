// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package hello implements the TTY diagnostics screen shown before the
// repository index. It reports what the connecting terminal supports (type,
// size, background, color profile) so the user can confirm their terminal is
// set up correctly, then advances to the repository index on enter.
package hello

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// DoneMsg is emitted when the user accepts the diagnostics screen (enter). The
// parent model uses it to advance to the next screen.
type DoneMsg struct{}

// Model is the TTY diagnostics screen.
type Model struct {
	term   string
	width  int
	height int

	// background and colorProfile are filled in asynchronously once the
	// terminal answers the queries issued in Init.
	background   string
	colorProfile string

	styles styles
}

// styles bundles the lipgloss styles used by the screen.
type styles struct {
	title   lipgloss.Style
	key     lipgloss.Style
	value   lipgloss.Style
	pending lipgloss.Style
	hint    lipgloss.Style
}

func defaultStyles() styles {
	return styles{
		title:   lipgloss.NewStyle().Foreground(lipgloss.Color("10")).Bold(true).Padding(0, 1),
		key:     lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		value:   lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		pending: lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Italic(true),
		hint:    lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
	}
}

// New builds the diagnostics screen. term/width/height are the values known up
// front (e.g. from the SSH PTY); they are refined by terminal queries and
// resize events.
func New(term string, width, height int) Model {
	return Model{
		term:         term,
		width:        width,
		height:       height,
		background:   "",
		colorProfile: "",
		styles:       defaultStyles(),
	}
}

// Init issues the terminal capability queries. Their answers arrive later as
// messages handled in Update.
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tea.RequestBackgroundColor,
	)
}

// Update handles terminal query answers, resizes, and the enter key.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.colorProfile = msg.String()
	case tea.BackgroundColorMsg:
		if msg.IsDark() {
			m.background = "dark"
		} else {
			m.background = "light"
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyPressMsg:
		if msg.String() == "enter" {
			return m, func() tea.Msg { return DoneMsg{} }
		}
	}
	return m, nil
}

// View renders the diagnostics table.
func (m Model) View() string {
	pending := m.styles.pending.Render("(querying…)")

	term := m.term
	if term == "" {
		term = m.styles.pending.Render("(unknown)")
	} else {
		term = m.styles.value.Render(term)
	}

	bg := pending
	if m.background != "" {
		bg = m.styles.value.Render(m.background)
	}
	profile := pending
	if m.colorProfile != "" {
		profile = m.styles.value.Render(m.colorProfile)
	}

	rows := [][2]string{
		{"Terminal", term},
		{"Size", m.styles.value.Render(fmt.Sprintf("%d×%d", m.width, m.height))},
		{"Background", bg},
		{"Color profile", profile},
	}

	var lines []string
	lines = append(lines, m.styles.title.Render("TTY diagnostics"), "")
	for _, r := range rows {
		key := m.styles.key.Width(16).Render(r[0])
		lines = append(lines, "  "+key+r[1])
	}
	lines = append(lines, "", m.styles.hint.Render("  Press enter to browse repositories."))

	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}
