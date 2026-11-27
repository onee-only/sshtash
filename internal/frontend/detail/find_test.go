// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/tests/utils/drive"
)

// findFor opens the find input, replaces the query it is seeded with by q
// and presses enter.
func findFor(m Model, q string) Model {
	m = drive.Press(m, ":")
	m, _ = m.Update(tea.KeyPressMsg{Code: 'u', Mod: tea.ModCtrl}) // clear the seed
	return drive.Press(m, append(strings.Split(q, ""), "enter")...)
}

// TestFindInputTakesText checks the screen's keys (help, leaving, the
// picker, copying) are typed into the query while it is typed, and so are
// pastes.
func TestFindInputTakesText(t *testing.T) {
	m := drive.Press(openPath(t, newFileKindsModel(t), "src/main.go"), ":", "?", "q", "b", "c", "tab")
	if m.footer.Expanded() || m.closed || m.picker.IsOpen() || m.tab != tabCode || !strings.Contains(lineWith(m, "/src/main.go"), "find  ?qbc") {
		t.Errorf("help %v, closed %v, picker %v, path line %q; want every key typed", m.footer.Expanded(), m.closed, m.picker.IsOpen(), lineWith(m, "/src/main.go"))
	}
	m, _ = m.Update(tea.PasteMsg{Content: "x\ny"})
	if !strings.Contains(lineWith(m, "/src/main.go"), "find  ?qbcx y") {
		t.Errorf("after paste: %q, want the newline as a space", lineWith(m, "/src/main.go"))
	}
}

// TestQClosesFile checks q goes back a step in the file view like esc: it
// clears a find first, then closes the file, and only then leaves the
// screen.
func TestQClosesFile(t *testing.T) {
	for name, m := range map[string]Model{
		"plain":     openPath(t, newFileKindsModel(t), "src/main.go"),
		"with find": findFor(openPath(t, newFileKindsModel(t), "src/main.go"), "main"),
	} {
		if lineWith(m, "• esc/q ") == "" {
			t.Errorf("%s: hints %q lack esc/q", name, lineWith(m, "• esc"))
		}
		if leaves(m, "q") {
			t.Errorf("%s: q left the screen", name)
		}
		if name == "with find" {
			if m = drive.Press(m, "q"); strings.Contains(lineWith(m, "/src/main.go"), "find") || !m.file.IsOpen() {
				t.Errorf("%s: q left %q, file open %v; want the find cleared", name, lineWith(m, "/src/main.go"), m.file.IsOpen())
			}
		}
		if m = drive.Press(m, "q"); m.file.IsOpen() || m.tab != tabCode || m.closed {
			t.Errorf("%s: q left file %q, tab %v, closed %v; want the Code tab", name, m.file.Path(), m.tab, m.closed)
		}
		if !leaves(m, "q") {
			t.Errorf("%s: second q did not leave the screen", name)
		}
	}
}
