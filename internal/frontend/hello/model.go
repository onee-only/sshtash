// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package hello implements the TTY diagnostics screen shown before the
// repository index. It reports what the connecting terminal supports (type,
// version, size, background, color profile) plus an ANSI color palette swatch,
// so the user can confirm their terminal is set up correctly, then advances to
// the repository index on enter.
package hello

import (
	"fmt"
	"strconv"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// DoneMsg is emitted when the user accepts the diagnostics screen (enter). The
// parent model uses it to advance to the next screen.
type DoneMsg struct{}

// Model is the TTY diagnostics screen.
type Model struct {
	term   string
	width  int
	height int

	// background, colorProfile and version are filled in asynchronously once
	// the terminal answers the queries issued in Init.
	background   string
	colorProfile string
	version      string

	// Capability probes, resolved asynchronously. graphics/keyboard are
	// decided when the primary device attributes report arrives (the sentinel
	// that follows the capability queries); sync is decided by the mode report.
	// Empty means still pending. Hyperlink support has no query and is derived
	// from the terminal name in View (see hyperlinkSupport).
	graphics string // "OK (kitty)" | "OK (sixel)" | "NO SUPPORT"
	keyboard string // "OK" | "NO SUPPORT"
	sync     string // "OK" | "NO SUPPORT"

	// kittyGraphics/kittyKeyboard record whether the terminal answered the
	// respective query before the device-attributes sentinel.
	kittyGraphics bool
	kittyKeyboard bool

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
		title:     lipgloss.NewStyle().Foreground(lipgloss.Color("10")).Bold(true).Padding(0, 1),
		key:       lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
		value:     lipgloss.NewStyle().Foreground(lipgloss.Color("15")),
		supported: lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		pending:   lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Italic(true),
		hint:      lipgloss.NewStyle().Foreground(lipgloss.Color("12")),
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
		version:      "",
		styles:       defaultStyles(),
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
	case tea.EnvMsg:
		// The TERM known at construction is empty in local mode (and merely the
		// pty-req value over SSH); the environment Bubble Tea reports at startup
		// is the authoritative value in both transports.
		if term := msg.Getenv("TERM"); term != "" {
			m.term = term
		}
	case tea.TerminalVersionMsg:
		m.version = msg.Name
	case uv.KittyGraphicsEvent:
		// The terminal answered the Kitty graphics query: it speaks the Kitty
		// graphics protocol.
		m.kittyGraphics = true
	case tea.KeyboardEnhancementsMsg:
		// The terminal answered the Kitty keyboard query.
		m.kittyKeyboard = true
		m.keyboard = "OK"
	case uv.PrimaryDeviceAttributesEvent:
		// Sentinel: every probe sent before DA1 has now had its chance to reply.
		switch {
		case m.kittyGraphics:
			m.graphics = "OK (kitty)"
		case containsInt(msg, 4): // DA1 attribute 4 == Sixel graphics.
			m.graphics = "OK (sixel)"
		default:
			m.graphics = "NO SUPPORT"
		}
		if !m.kittyKeyboard {
			m.keyboard = "NO SUPPORT"
		}
	case tea.ModeReportMsg:
		if msg.Mode == ansi.ModeSynchronizedOutput {
			if msg.Value.IsNotRecognized() {
				m.sync = "NO SUPPORT"
			} else {
				m.sync = "OK"
			}
		}
	case tea.WindowSizeMsg:
		m.width = msg.Width
		m.height = msg.Height
	case tea.KeyPressMsg:
		if s := msg.String(); s == "enter" || s == "space" {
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
	// The terminal's self-reported name/version rides alongside TERM as a dim,
	// secondary detail, e.g. "xterm-ghostty (ghostty 1.3.0)".
	if m.version != "" {
		term += " " + m.styles.key.Render("("+m.version+")")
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

	caps := [][2]string{
		{"Graphics", m.capValue(m.graphics)},
		{"Keyboard", m.capValue(m.keyboard)},
		{"Sync output", m.capValue(m.sync)},
		{"Hyperlink", m.capValue(m.hyperlinkSupport())},
	}

	var lines []string
	lines = append(lines, m.styles.title.Render("TTY diagnostics"), "")
	for _, r := range rows {
		key := m.styles.key.Width(16).Render(r[0])
		lines = append(lines, "  "+key+r[1])
	}
	lines = append(lines, "", "  "+m.styles.key.Render("Color Palette"))
	lines = append(lines, m.paletteView()...)
	lines = append(lines, "", "  "+m.styles.key.Render("Capabilities"))
	for _, c := range caps {
		key := m.styles.key.Width(16).Render(c[0])
		lines = append(lines, "  "+key+c[1])
	}
	lines = append(lines, "", m.styles.hint.Render("  Press enter or space to continue."))

	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

// capValue styles a capability result: dim italic while pending, green when
// supported, dim when unsupported.
func (m Model) capValue(v string) string {
	switch {
	case v == "":
		return m.styles.pending.Render("(querying…)")
	case strings.HasPrefix(v, "OK"):
		return m.styles.supported.Render(v)
	default:
		return m.styles.key.Render(v)
	}
}

// hyperlinkSupport guesses OSC 8 hyperlink support from the terminal name.
// Unlike graphics, keyboard or clipboard, OSC 8 has no query sequence to probe,
// so this is a best-effort allowlist of terminals known to render hyperlinks,
// matched against the self-reported version string and TERM. A terminal absent
// from the list is reported unsupported even if it actually renders them, and a
// terminal whose name is not yet known reads as still pending.
func (m Model) hyperlinkSupport() string {
	name := strings.ToLower(m.version + " " + m.term)
	if strings.TrimSpace(name) == "" {
		return ""
	}
	known := []string{
		"kitty", "ghostty", "wezterm", "iterm", "foot", "konsole",
		"rio", "contour", "vte", "gnome", "alacritty", "hyper",
		"mintty", "wsltty", "tabby", "rxvt-unicode",
	}
	for _, k := range known {
		if strings.Contains(name, k) {
			return "OK"
		}
	}
	return "NO SUPPORT"
}

// containsInt reports whether xs contains x.
func containsInt(xs []int, x int) bool {
	for _, v := range xs {
		if v == x {
			return true
		}
	}
	return false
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
