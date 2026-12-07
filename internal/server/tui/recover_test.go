// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package tui

import (
	"testing"

	tea "charm.land/bubbletea/v2"
)

// boom is a model that panics on the message "update", and replies to
// "command" with a command that does.
type boom struct{}

func (boom) Init() tea.Cmd { return nil }

func (b boom) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg {
	case "update":
		panic("in Update")
	case "command":
		return b, tea.Batch(func() tea.Msg { return "fine" }, func() tea.Msg { panic("in a command") })
	}
	return b, nil
}

func (boom) View() tea.View { return tea.NewView("") }

// quits reports whether cmd ends the program.
func quits(cmd tea.Cmd) bool {
	if cmd == nil {
		return false
	}
	_, ok := cmd().(tea.QuitMsg)
	return ok
}

// TestRecover checks a panic in Update, or in a command, ends the program
// and marks it failed; and that a message before it is passed on.
func TestRecover(t *testing.T) {
	f := newFailure()
	m := withRecover(t.Context(), boom{}, f)
	if _, cmd := m.Update("fine"); cmd != nil || f.Failed() {
		t.Fatal("a message that does not panic failed")
	}
	if _, cmd := m.Update("update"); !quits(cmd) || !f.Failed() {
		t.Error("a panic in Update did not end the program")
	}

	f = newFailure()
	m = withRecover(t.Context(), boom{}, f)
	_, cmd := m.Update("command")
	batch, _ := cmd().(tea.BatchMsg)
	if len(batch) != 2 || batch[0]() != "fine" {
		t.Fatalf("the batch was not passed on: %v", batch)
	}
	if msg := batch[1](); msg != (failedMsg{}) || !f.Failed() {
		t.Errorf("a panic in a command replied %v", msg)
	}
	if _, cmd := m.Update(failedMsg{}); !quits(cmd) {
		t.Error("failedMsg did not end the program")
	}
	if msg := m.waitFailure()(); msg != (failedMsg{}) {
		t.Errorf("waiting for a failure, once failed: %v", msg)
	}
}
