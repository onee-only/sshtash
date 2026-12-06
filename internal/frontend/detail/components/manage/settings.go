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
)

// setting is a plugin's setting, as the tab has it.
type setting struct {
	ext.Setting
	read   bool   // Get answered with one of its choices
	value  int    // the choice it is, read or saved
	chosen int    // the choice switched to, while choosing
	err    string // why it was not read, or not saved
}

// tabs numbers the tabs, process-wide, so that a reply for another
// screen's tab is not this one's.
var tabs atomic.Uint64

// settingReadMsg is a setting's Get's answer.
type settingReadMsg struct {
	tab   uint64
	i     int
	value string
	err   error
}

// settingsSavedMsg is the answers of the settings' Set: by setting, the
// choice saved and its error.
type settingsSavedMsg struct {
	tab   uint64
	saved map[int]settingSaved
}

type settingSaved struct {
	chosen int
	err    error
}

// WithSettings shows the plugins' settings, after the repository's: read
// as Init runs, and switched between and saved on s.
func (m Model) WithSettings(settings []ext.Setting) Model {
	m.settings = m.settings[:0:0]
	for _, st := range settings {
		m.settings = append(m.settings, setting{Setting: st})
	}
	return m.follow()
}

// Init reads the settings.
func (m Model) Init() tea.Cmd {
	var cmds []tea.Cmd
	for i, st := range m.settings {
		ctx, get, tab := m.ctx, st.Get, m.id
		cmds = append(cmds, func() tea.Msg {
			v, err := get(ctx)
			return settingReadMsg{
				tab:   tab,
				i:     i,
				value: v,
				err:   err,
			}
		})
	}
	return tea.Batch(cmds...)
}

// settingRead takes a setting's Get's answer.
func (m Model) settingRead(msg settingReadMsg) Model {
	if msg.tab != m.id || msg.i >= len(m.settings) {
		return m
	}
	m.settings = slices.Clone(m.settings)
	st := &m.settings[msg.i]
	switch i := slices.IndexFunc(st.Choices, func(c ext.Choice) bool { return c.Value == msg.value }); {
	case msg.err != nil:
		st.err = "Could not read it: " + message(msg.err)
	case i < 0:
		st.err = "It is " + msg.value + ", which is not one of its choices."
	default:
		st.read, st.value, st.chosen, st.err = true, i, i, ""
	}
	return m
}

// readable is the settings read, which may be changed, by index.
func (m Model) readable() []int {
	var out []int
	for i, st := range m.settings {
		if st.read {
			out = append(out, i)
		}
	}
	return out
}

// choose starts switching between the settings' choices, at the first
// read.
func (m Model) choose() Model {
	r := m.readable()
	if len(r) == 0 {
		return m
	}
	m.settings = slices.Clone(m.settings)
	for i := range m.settings {
		m.settings[i].chosen = m.settings[i].value
	}
	m.mode, m.at = choosing, r[0]
	return m
}

// chooseKey handles a key while choosing: ←/→ and space switch the
// setting's choice, ↑/↓ and tab move between settings, enter saves what
// was switched, esc leaves it as it was.
func (m Model) chooseKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.busy {
		return m, nil
	}
	r := m.readable()
	at := slices.Index(r, m.at)
	switch msg.String() {
	case "esc":
		m.mode = viewing
	case "enter":
		return m.saveSettings()
	case "up", "shift+tab":
		m.at = r[(at+len(r)-1)%len(r)]
	case "down", "tab":
		m.at = r[(at+1)%len(r)]
	case "left", "right", "space":
		m.settings = slices.Clone(m.settings)
		st := &m.settings[m.at]
		step := 1
		if msg.String() == "left" {
			step = len(st.Choices) - 1
		}
		st.chosen = (st.chosen + step) % len(st.Choices)
	}
	return m, nil
}

// saveSettings saves the settings switched, one after another; none
// switched, it leaves.
func (m Model) saveSettings() (Model, tea.Cmd) {
	changed := map[int]ext.Setting{}
	chosen := map[int]int{}
	for i, st := range m.settings {
		if st.read && st.chosen != st.value {
			changed[i], chosen[i] = st.Setting, st.chosen
		}
	}
	if len(changed) == 0 {
		m.mode = viewing
		return m, nil
	}
	m.busy = true
	ctx, tab := m.ctx, m.id
	return m, func() tea.Msg {
		saved := map[int]settingSaved{}
		for i, st := range changed {
			saved[i] = settingSaved{
				chosen: chosen[i],
				err:    st.Set(ctx, st.Choices[chosen[i]].Value),
			}
		}
		return settingsSavedMsg{
			tab:   tab,
			saved: saved,
		}
	}
}

// settingsSaved takes the answers of the settings' Set: those saved are
// as chosen, those not say why. All saved, the tab leaves choosing.
func (m Model) settingsSaved(msg settingsSavedMsg) Model {
	if msg.tab != m.id {
		return m
	}
	m.busy = false
	m.settings = slices.Clone(m.settings)
	failed := false
	for i, s := range msg.saved {
		st := &m.settings[i]
		if s.err != nil {
			st.err, failed = "Not saved: "+message(s.err), true
			continue
		}
		st.value, st.err = s.chosen, ""
	}
	if !failed {
		m.mode = viewing
	}
	return m
}

// settingsView draws each setting under its heading: the choice it is
// (or is being switched to), what that means, and what went wrong; and
// says the lines start to end of the one switched, while choosing.
func (m Model) settingsView(b *strings.Builder) (start, end int, ok bool) {
	st := m.styles
	at := func() int { return strings.Count(b.String(), "\n") }
	for i, s := range m.settings {
		b.WriteString("\n\n\n")
		if m.mode == choosing && i == m.at {
			start, ok = at(), true
		}
		b.WriteString(st.Heading.Render(s.Name) + "\n\n")
		if !s.read {
			if s.err == "" {
				b.WriteString(st.Note.Render("Loading…"))
			} else {
				b.WriteString(st.Error.Render(s.err))
			}
			continue
		}
		c := s.Choices[s.value]
		value := st.Value.Render(c.Name)
		if m.mode == choosing {
			c = s.Choices[s.chosen]
			value = st.Value.Render(c.Name)
			if i == m.at {
				value = st.Form.Focused.Render("‹ " + c.Name + " ›")
			}
			if s.chosen != s.value {
				value += st.Note.Render("  (was " + s.Choices[s.value].Name + ")")
			}
		}
		b.WriteString(value)
		if c.Note != "" {
			b.WriteString("\n" + st.Note.Render(c.Note))
		}
		if s.err != "" {
			b.WriteString("\n" + st.Error.Render(s.err))
		}
		if m.mode == choosing && i == m.at {
			end = at()
		}
	}
	if m.mode == choosing && m.busy {
		b.WriteString("\n\n" + st.Note.Render("Saving…"))
		end = at()
	}
	return start, end, ok
}

// chooseHints are the hints while choosing.
func (m Model) chooseHints() []keyhint.Binding {
	if m.busy {
		return nil
	}
	hints := []keyhint.Binding{keyhint.Bind("←/→", "switch")}
	if len(m.readable()) > 1 {
		hints = append(hints, keyhint.Bind("↑/↓", "setting").Dropped(1))
	}
	return append(hints, keyhint.Bind("enter", "save"), keyhint.Bind("esc", "cancel"))
}
