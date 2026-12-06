// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package hello implements the first screen, shown before the repository
// index. It says which sshtash this is, what it is licensed under and where
// its source is; then what the connecting terminal supports (type, version,
// size, background, color profile) plus an ANSI color palette swatch, so the
// user can confirm their terminal is set up correctly. It advances to the
// repository index on enter, and shows the licenses of what sshtash is built
// with on l.
package hello

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
)

// DoneMsg is emitted when the user accepts the diagnostics screen (enter). The
// parent model uses it to advance to the next screen.
type DoneMsg struct{}

// LicensesMsg is emitted when the user asks for the licenses of what sshtash
// is built with (l).
type LicensesMsg struct{}

// Model is the first screen.
type Model struct {
	width  int
	height int

	version string // sshtash's (see license.Version)
	source  string // where its source is

	// probes is what the terminal has answered so far (see Init); TERM
	// starts as the value known up front. Hyperlink support has no query
	// and is guessed from the terminal's names (see hyperlinks).
	probes probes

	styles styles
}

// styles bundles the lipgloss styles used by the screen.
type styles struct {
	title     lipgloss.Style
	key       lipgloss.Style
	value     lipgloss.Style
	supported lipgloss.Style
	pending   lipgloss.Style
	hint      lipgloss.Style
}

func defaultStyles() styles {
	return styles{
		title:     lipgloss.NewStyle().Foreground(palette.Green).Bold(true),
		key:       lipgloss.NewStyle().Foreground(palette.Subtle),
		value:     lipgloss.NewStyle().Foreground(palette.Bright),
		supported: lipgloss.NewStyle().Foreground(palette.Green),
		pending:   lipgloss.NewStyle().Foreground(palette.Subtle).Italic(true),
		hint:      lipgloss.NewStyle().Foreground(palette.Accent),
	}
}

// New builds the first screen, saying source is where sshtash's source is.
// term/width/height are the values known up front (e.g. from the SSH PTY);
// they are refined by terminal queries and resize events.
func New(term string, width, height int, source string) Model {
	return Model{
		width:   width,
		height:  height,
		version: license.Version(),
		source:  source,
		probes:  probes{term: term},
		styles:  defaultStyles(),
	}
}

// Init issues the terminal capability queries. Their answers arrive later as
// messages handled in Update.
//
// The graphics/keyboard probes are written as one raw burst: a Kitty graphics
// query, a Kitty keyboard query, then a primary device attributes (DA1) query.
// A terminal answers each supported query in order, and every terminal answers
// DA1, so the DA1 reply acts as a sentinel: whatever probe replies have arrived
// by then tell us what is supported. (Synchronized-output mode 2026 is queried
// automatically by Bubble Tea at startup and answered with a ModeReportMsg.)
func (m Model) Init() tea.Cmd {
	probe := ansi.KittyGraphics([]byte("AAAA"), "i=31", "s=1", "v=1", "a=q", "t=d", "f=24") +
		ansi.RequestKittyKeyboard +
		ansi.RequestPrimaryDeviceAttributes
	return tea.Batch(
		tea.RequestBackgroundColor,
		tea.RequestTerminalVersion,
		tea.Raw(probe),
	)
}

// Observe takes msg if it answers one of the screen's queries, whichever
// screen is shown as it comes, and reports whether it did.
func (m Model) Observe(msg tea.Msg) (Model, bool) {
	p, ok := m.probes.observe(msg)
	if ok {
		m.probes = p
	}
	return m, ok
}

// Update handles terminal query answers, resizes, and the enter and l keys.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if p, ok := m.probes.observe(msg); ok {
		m.probes = p
		return m, nil
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyPressMsg:
		switch msg.String() {
		case "enter", "space":
			return m, func() tea.Msg { return DoneMsg{} }
		case "l":
			return m, func() tea.Msg { return LicensesMsg{} }
		}
	}
	return m, nil
}

// pending is how a value still being queried is shown.
const pending = "(querying…)"

// View renders which sshtash this is, then the diagnostics table.
func (m Model) View() string {
	p := m.probes
	term := p.term
	if term == "" {
		term = m.styles.pending.Render("(unknown)")
	} else {
		term = m.styles.value.Render(term)
	}
	// The terminal's self-reported name/version rides alongside TERM as a dim,
	// secondary detail, e.g. "xterm-ghostty (ghostty 1.3.0)".
	if p.version != "" {
		term += " " + m.styles.key.Render("("+p.version+")")
	}

	lines := []string{
		m.styles.title.Render("sshtash") + " " + m.styles.value.Render(m.version),
		m.styles.key.Render("Licensed under " + license.Name + ", without warranty."),
		m.styles.key.Render("Source: ") + m.styles.value.Render(m.source),
		"",
		m.styles.title.Render("Your TTY:"),
		"",
	}
	lines = append(lines, m.table(
		"Terminal", term,
		"Size", m.styles.value.Render(fmt.Sprintf("%d×%d", m.width, m.height)),
		"Background", m.queried(p.background),
		"Color profile", m.queried(p.colorProfile),
	)...)
	lines = append(lines, "", "  "+m.styles.key.Render("Color Palette"))
	lines = append(lines, m.paletteView()...)
	lines = append(lines, "", "  "+m.styles.key.Render("Capabilities"))
	lines = append(lines, m.table(
		"Graphics", m.capValue(p.graphics),
		"Keyboard", m.capValue(p.keyboard),
		"Sync output", m.capValue(p.sync),
		"Hyperlink", m.capValue(hyperlinks(p.version, p.term)),
	)...)
	lines = append(lines, "", m.styles.hint.Render("Press enter or space to continue, l for licenses, esc or q to quit."))

	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

// table renders key, value pairs as indented rows with the values aligned.
func (m Model) table(pairs ...string) []string {
	key := m.styles.key.Width(16)
	rows := make([]string, 0, len(pairs)/2)
	for i := 0; i+1 < len(pairs); i += 2 {
		rows = append(rows, "  "+key.Render(pairs[i])+pairs[i+1])
	}
	return rows
}

// queried styles a value answered by a terminal query, or the pending note.
func (m Model) queried(v string) string {
	if v == "" {
		return m.styles.pending.Render(pending)
	}
	return m.styles.value.Render(v)
}

// capValue styles a capability result: dim italic while pending, green when
// supported, dim when unsupported.
func (m Model) capValue(v string) string {
	switch {
	case v == "":
		return m.styles.pending.Render(pending)
	case strings.HasPrefix(v, supported):
		return m.styles.supported.Render(v)
	default:
		return m.styles.key.Render(v)
	}
}

// paletteView renders the 16 ANSI colors as a fastfetch-style swatch: the eight
// normal colors (0–7) on one row and the eight bright colors (8–15) below, each
// shown as a block painted in that color. Lines are indented to match the table.
func (m Model) paletteView() []string {
	row := func(start int) string {
		blocks := make([]string, 0, 8)
		for i := start; i < start+8; i++ {
			block := lipgloss.NewStyle().
				Background(lipgloss.Color(strconv.Itoa(i))).
				Render("  ")
			blocks = append(blocks, block)
		}
		return "  " + lipgloss.JoinHorizontal(lipgloss.Top, blocks...)
	}
	return []string{row(0), row(8)}
}
