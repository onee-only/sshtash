// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package licenses is the screen listing what sshtash is built with, each
// module with its version, and showing a module's license notice on enter.
// It is reached from the hello screen, and esc or q go back a step: from a
// notice to the list, from the list out (BackMsg).
package licenses

import (
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/internal/frontend/components/footer"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

// BackMsg is emitted when the user leaves the list (esc or q).
type BackMsg struct{}

// Model is the licenses screen.
type Model struct {
	notices       []license.Notice
	width, height int

	cursor int // the notice under the cursor
	offset int // the list's first row shown

	open   bool     // the cursor's notice is shown
	text   []string // its lines, wrapped to the width
	scroll int      // the notice's first line shown

	footer footer.Model
	styles styles
}

type styles struct {
	title, note, value, cursor, missing lipgloss.Style
}

func defaultStyles() styles {
	return styles{
		title:   lipgloss.NewStyle().Foreground(palette.Green).Bold(true),
		note:    lipgloss.NewStyle().Foreground(palette.Subtle),
		value:   lipgloss.NewStyle().Foreground(palette.Bright),
		cursor:  lipgloss.NewStyle().Foreground(palette.Accent).Bold(true),
		missing: lipgloss.NewStyle().Foreground(palette.Red),
	}
}

// New is the screen listing notices, width by height.
func New(notices []license.Notice, width, height int) Model {
	m := Model{notices: notices, footer: footer.New(keyhint.DefaultStyles()), styles: defaultStyles()}
	return m.SetSize(width, height)
}

// SetSize lays the screen out width by height.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = width, height
	m.footer = m.footer.SetWidth(width)
	if m.open {
		m.text = m.wrap()
		m.scroll = m.clampScroll(m.scroll)
	}
	m.offset = m.follow()
	return m
}

// header is how many lines are drawn above the body.
const header = 3

// bodyHeight is how many lines the list, or the notice, has.
func (m Model) bodyHeight() int {
	return max(m.height-header-1-m.footer.Height(m.hints()...), 1)
}

// Update handles keys and resizes.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.SetSize(msg.Width, msg.Height), nil
	case tea.KeyPressMsg:
		if msg.String() == "?" {
			m.footer = m.footer.Toggle()
			return m.SetSize(m.width, m.height), nil
		}
		if m.open {
			return m.noticeKey(msg), nil
		}
		return m.listKey(msg)
	}
	return m, nil
}

func (m Model) listKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	last := len(m.notices) - 1
	switch msg.String() {
	case "esc", "q":
		return m, func() tea.Msg { return BackMsg{} }
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = max(min(m.cursor+1, last), 0)
	case "pgup", "left":
		m.cursor = max(m.cursor-m.bodyHeight(), 0)
	case "pgdown", "right":
		m.cursor = max(min(m.cursor+m.bodyHeight(), last), 0)
	case "home", "g":
		m.cursor = 0
	case "end", "G":
		m.cursor = max(last, 0)
	case "enter", "space":
		if len(m.notices) > 0 {
			m.open, m.scroll = true, 0
			m.text = m.wrap()
		}
	}
	m.offset = m.follow()
	return m, nil
}

func (m Model) noticeKey(msg tea.KeyPressMsg) Model {
	switch msg.String() {
	case "esc", "q":
		m.open, m.text = false, nil
	case "up", "k":
		m.scroll--
	case "down", "j":
		m.scroll++
	case "pgup", "left":
		m.scroll -= m.bodyHeight()
	case "pgdown", "right", "space":
		m.scroll += m.bodyHeight()
	case "home", "g":
		m.scroll = 0
	case "end", "G":
		m.scroll = len(m.text)
	}
	m.scroll = m.clampScroll(m.scroll)
	return m
}

// follow is the list's offset, moved as little as may be to show the
// cursor.
func (m Model) follow() int {
	return widget.Follow(m.offset, m.cursor, m.cursor, len(m.notices), m.bodyHeight())
}

func (m Model) clampScroll(s int) int {
	return max(min(s, len(m.text)-m.bodyHeight()), 0)
}

// wrap is the cursor's notice, in lines no wider than the screen.
func (m Model) wrap() []string {
	n := m.notices[m.cursor]
	text := strings.TrimRight(n.Text, "\n")
	if text == "" {
		text = noNotice(n)
	}
	return strings.Split(ansi.Wrap(text, max(m.width, 1), ""), "\n")
}

// noNotice says why a module has no notice to show.
func noNotice(n license.Notice) string {
	if n.Replaced != "" {
		return "No notice is kept of " + n.Replaced + ", which " + n.Module + " is replaced with: see its own license."
	}
	return "No notice is kept of " + n.Module + ": see its own license."
}

func (m Model) hints() []keyhint.Binding {
	if m.open {
		return []keyhint.Binding{
			keyhint.Bind("↑/↓", "scroll"),
			keyhint.Bind("←/→", "page").Dropped(2),
			keyhint.Bind("g/G", "top/end").Dropped(1),
			keyhint.Bind("esc/q", "back"),
		}
	}
	return []keyhint.Binding{
		keyhint.Bind("↑/↓", "move"),
		keyhint.Bind("←/→", "page").Dropped(2),
		keyhint.Bind("enter", "read"),
		keyhint.Bind("esc/q", "back"),
	}
}

// View renders the list, or the notice open.
func (m Model) View() string {
	var head, sub string
	var body []string
	h := m.bodyHeight()
	if m.open {
		n := m.notices[m.cursor]
		head = m.styles.title.Render(n.Module) + " " + m.styles.value.Render(n.Version)
		sub = m.styles.note.Render("Its license notice.")
		if n.Replaced != "" {
			sub = m.styles.note.Render("Replaced by " + n.Replaced + ": its license notice.")
		}
		body = m.text[m.scroll:min(m.scroll+h, len(m.text))]
	} else {
		head = m.styles.title.Render("Licenses")
		sub = m.styles.note.Render("What this sshtash is built with: enter shows a module's license notice.")
		body = m.list(h)
	}
	lines := append([]string{widget.Truncate(head, m.width), widget.Truncate(sub, m.width), ""}, body...)
	for len(lines) < header+h {
		lines = append(lines, "")
	}
	lines = append(lines, "", m.footer.View(m.hints()...))
	return lipgloss.JoinVertical(lipgloss.Left, lines...)
}

// list is the list's rows shown, h of them at most.
func (m Model) list(h int) []string {
	width := 0
	for _, n := range m.notices {
		width = max(width, ansi.StringWidth(n.Module))
	}
	width = min(width, max(m.width-24, 8))
	var rows []string
	for i := m.offset; i < min(m.offset+h, len(m.notices)); i++ {
		n := m.notices[i]
		mark, name := "  ", n.Module
		if i == m.cursor {
			mark, name = m.styles.cursor.Render("> "), m.styles.cursor.Render(n.Module)
		}
		name = widget.Truncate(name, width)
		row := mark + name + strings.Repeat(" ", max(width-ansi.StringWidth(name), 0)) + "  " + m.styles.value.Render(n.Version)
		if n.Replaced != "" {
			row += m.styles.note.Render(" → replaced by " + n.Replaced)
		}
		if n.Text == "" {
			row += m.styles.missing.Render(" · no notice")
		}
		rows = append(rows, widget.Truncate(row, m.width))
	}
	return rows
}
