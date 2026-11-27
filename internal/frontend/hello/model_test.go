// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package hello

import (
	"image/color"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/tests/utils/drive"
)

// row is the plain view's row for key, or "".
func row(m Model, key string) string {
	for _, l := range strings.Split(ansi.Strip(m.View()), "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), key) {
			return l
		}
	}
	return ""
}

// TestAnswersShown checks the rows read as pending until the terminal
// answers, and then show its answers.
func TestAnswersShown(t *testing.T) {
	m := New("xterm", 80, 24)
	for _, key := range []string{"Background", "Graphics", "Keyboard", "Sync output"} {
		if !strings.Contains(row(m, key), pending) {
			t.Errorf("%s row before any answer = %q, want pending", key, row(m, key))
		}
	}
	if r := row(m, "Hyperlink"); !strings.Contains(r, unsupported) {
		t.Errorf("Hyperlink row for xterm = %q, want %s", r, unsupported)
	}

	for _, msg := range []tea.Msg{
		tea.EnvMsg{"TERM=xterm-kitty"},
		tea.TerminalVersionMsg{Name: "kitty 0.40"},
		tea.BackgroundColorMsg{Color: color.White},
		uv.KittyGraphicsEvent{},
		uv.PrimaryDeviceAttributesEvent{62},
		tea.ModeReportMsg{Mode: ansi.ModeSynchronizedOutput, Value: ansi.ModeReset},
		tea.WindowSizeMsg{Width: 120, Height: 40},
	} {
		m = drive.Send(m, msg)
	}
	for key, want := range map[string]string{
		"Terminal":    "xterm-kitty (kitty 0.40)",
		"Size":        "120×40",
		"Background":  "light",
		"Graphics":    "OK (kitty)",
		"Keyboard":    unsupported,
		"Sync output": supported,
		"Hyperlink":   supported,
	} {
		if r := row(m, key); !strings.Contains(r, want) {
			t.Errorf("%s row = %q, want %q", key, r, want)
		}
	}
}

func TestContinue(t *testing.T) {
	m := New("", 80, 24)
	for _, key := range []string{"enter", "space"} {
		if _, cmd := m.Update(drive.Key(key)); cmd == nil || cmd() != (DoneMsg{}) {
			t.Errorf("%s did not continue", key)
		}
	}
	if _, cmd := m.Update(drive.Key("j")); cmd != nil {
		t.Error("j started something")
	}
}
