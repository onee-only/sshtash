// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package manage

import (
	"slices"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
)

// section is a plugin's section, and the id its replies carry.
type section struct {
	id uint64
	ext.Section
}

// sectionIDs numbers the sections, process-wide, so that a reply for
// another screen's section is no section's here.
var sectionIDs atomic.Uint64

// sectionMsg is a reply to a command of the section id, for it alone.
type sectionMsg struct {
	id  uint64
	msg tea.Msg
}

// sectionHeading is the lines a section's heading takes, over it.
const sectionHeading = 2

// WithSections shows the plugins' sections, after the repository's:
// started as Init runs, and selected with s.
func (m Model) WithSections(sections []ext.Section) Model {
	m.sections = m.sections[:0:0]
	for _, s := range sections {
		m.sections = append(m.sections, section{
			id:      sectionIDs.Add(1),
			Section: s.SetSize(m.width, m.sectionHeight()),
		})
	}
	return m.follow()
}

// sectionHeight is how many lines a section may take at once: what the tab
// shows, less its heading.
func (m Model) sectionHeight() int { return max(m.height-sectionHeading, 1) }

// sized is m's sections at the tab's size.
func (m Model) sized() Model {
	m.sections = slices.Clone(m.sections)
	for i := range m.sections {
		m.sections[i].Section = m.sections[i].SetSize(m.width, m.sectionHeight())
	}
	return m
}

// Init starts the sections.
func (m Model) Init() tea.Cmd {
	cmds := make([]tea.Cmd, len(m.sections))
	for i, s := range m.sections {
		cmds[i] = wrapSection(s.id, s.Init())
	}
	return tea.Batch(cmds...)
}

// updateSection hands msg to the section i.
func (m Model) updateSection(i int, msg tea.Msg) (Model, tea.Cmd) {
	// A copy: the tab is a value, and its copies share the slice.
	m.sections = slices.Clone(m.sections)
	s := &m.sections[i]
	var cmd tea.Cmd
	s.Section, cmd = s.Update(msg)
	return m, wrapSection(s.id, cmd)
}

// toSections hands msg to every section.
func (m Model) toSections(msg tea.Msg) (Model, tea.Cmd) {
	cmds := make([]tea.Cmd, len(m.sections))
	for i := range m.sections {
		m, cmds[i] = m.updateSection(i, msg)
	}
	return m, tea.Batch(cmds...)
}

// replied hands a reply to the section it is for, if it is one of this
// tab's.
func (m Model) replied(msg sectionMsg) (Model, tea.Cmd) {
	for i, s := range m.sections {
		if s.id == msg.id {
			return m.updateSection(i, msg.msg)
		}
	}
	return m, nil
}

// wrapSection is cmd, a section's, replying for the section id alone.
// Batches and sequences are wrapped within, keeping their kind; the
// runtime's other messages (a clipboard to set) are left for it.
func wrapSection(id uint64, cmd tea.Cmd) tea.Cmd {
	return teacmd.Leaves(cmd, func(c tea.Cmd) tea.Msg {
		msg := c()
		if msg == nil || teacmd.Runtime(msg) {
			return msg
		}
		return sectionMsg{
			id:  id,
			msg: msg,
		}
	})
}

// selectSection selects the section i, leaving the one selected.
func (m Model) selectSection(i int) (Model, tea.Cmd) {
	var left tea.Cmd
	if m.mode == selecting {
		m, left = m.updateSection(m.at, ext.SelectMsg{})
	}
	m.mode, m.at = selecting, i
	m, cmd := m.updateSection(i, ext.SelectMsg{Selected: true})
	return m, tea.Batch(left, cmd)
}

// sectionKey handles a key while a section is selected: tab and
// shift+tab select the next and previous one, esc and q leave them, and
// the section has the rest; while it is typing, every key.
func (m Model) sectionKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.sections[m.at].Typing() {
		return m.updateSection(m.at, msg)
	}
	n := len(m.sections)
	switch msg.String() {
	case "esc", "q":
		m, cmd := m.updateSection(m.at, ext.SelectMsg{})
		m.mode = viewing
		return m, cmd
	case "tab":
		return m.selectSection((m.at + 1) % n)
	case "shift+tab":
		return m.selectSection((m.at + n - 1) % n)
	}
	return m.updateSection(m.at, msg)
}

// sectionsView draws each section under its heading, and says the lines
// start to end of the one selected.
func (m Model) sectionsView(b *strings.Builder) (start, end int, ok bool) {
	st := m.styles
	at := func() int { return strings.Count(b.String(), "\n") }
	for i, s := range m.sections {
		b.WriteString("\n\n\n")
		selected := m.mode == selecting && i == m.at
		if selected {
			start, ok = at(), true
		}
		heading := st.Heading.Render(s.Title())
		if selected {
			heading = st.Form.Focused.Render(s.Title())
		}
		b.WriteString(heading + "\n\n")
		b.WriteString(strings.TrimSuffix(s.View(), "\n"))
		if selected {
			end = at()
		}
	}
	return start, end, ok
}

// sectionHints are the hints while a section is selected: its own, and
// how to move between them and leave.
func (m Model) sectionHints() []keyhint.Binding {
	s := m.sections[m.at]
	hints := s.Hints()
	if s.Typing() {
		return hints
	}
	if len(m.sections) > 1 {
		hints = append(hints, keyhint.Bind("tab", "next section").Dropped(1))
	}
	return append(hints, keyhint.Bind("esc", "back"))
}
