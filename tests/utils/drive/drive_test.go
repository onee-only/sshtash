// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package drive

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// counter counts the keys it sees, and on "b" starts a batch of two
// commands, the second of which starts one more.
type counter struct{ keys, msgs int }

type ping struct{}

func (c counter) Init() tea.Cmd  { return nil }
func (c counter) View() tea.View { return tea.NewView("") }
func (c counter) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		c.keys++
		if msg.String() == "b" {
			pong := func() tea.Msg { return ping{} }
			return c, tea.Batch(pong, func() tea.Msg { return tea.BatchMsg{pong} })
		}
	case ping:
		c.msgs++
	}
	return c, nil
}

func TestPressRunsCommands(t *testing.T) {
	m := Press(counter{}, "a", "b", "enter").(counter)
	if m.keys != 3 || m.msgs != 2 {
		t.Errorf("keys %d msgs %d, want 3 and 2", m.keys, m.msgs)
	}
}

func TestKeyNames(t *testing.T) {
	for _, name := range []string{"enter", "esc", "tab", "shift+tab", "up", "down", "left", "right", "space", "j", "q", ":"} {
		if got := Key(name).String(); got != name {
			t.Errorf("Key(%q).String() = %q", name, got)
		}
	}
}
