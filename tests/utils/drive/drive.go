// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package drive runs a Bubble Tea model without a terminal, for tests and
// benchmarks: commands run synchronously, in the calling goroutine, and the
// messages they yield are fed straight back into the model.
//
// Commands must return promptly: one that ticks (a blinking cursor, for
// example) would be run again for every message it yields.
package drive

import (
	tea "charm.land/bubbletea/v2"
)

// Run executes cmd and feeds every message it yields back into m, flattening
// batches, until no command is left. It returns the final model.
func Run(m tea.Model, cmd tea.Cmd) tea.Model {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case nil:
	case tea.BatchMsg:
		for _, c := range msg {
			m = Run(m, c)
		}
	default:
		return Send(m, msg)
	}
	return m
}

// Send delivers msg to m and runs whatever it starts.
func Send(m tea.Model, msg tea.Msg) tea.Model {
	m, cmd := m.Update(msg)
	return Run(m, cmd)
}

// Press sends key presses, named as tea.KeyPressMsg.String reports them
// ("enter", "esc", "j"), one at a time.
func Press(m tea.Model, keys ...string) tea.Model {
	for _, k := range keys {
		m = Send(m, Key(k))
	}
	return m
}

// Key is the key press with the given name.
func Key(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "esc":
		return tea.KeyPressMsg{Code: tea.KeyEscape}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "shift+tab":
		return tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift}
	case "up":
		return tea.KeyPressMsg{Code: tea.KeyUp}
	case "down":
		return tea.KeyPressMsg{Code: tea.KeyDown}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	case "space":
		return tea.KeyPressMsg{Code: tea.KeySpace, Text: " "}
	}
	r := []rune(name)
	return tea.KeyPressMsg{Code: r[0], Text: name}
}
