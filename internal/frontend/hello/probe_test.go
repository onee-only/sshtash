// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package hello

import (
	"image/color"
	"testing"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// observeAll feeds the answers to fresh probes, in order.
func observeAll(t *testing.T, answers ...tea.Msg) probes {
	t.Helper()
	var p probes
	for _, a := range answers {
		var ok bool
		if p, ok = p.observe(a); !ok {
			t.Fatalf("%T was not taken as an answer", a)
		}
	}
	return p
}

// TestGraphicsAtSentinel checks graphics support is decided by what the
// terminal answered before its device attributes, and stays pending until
// those arrive.
func TestGraphicsAtSentinel(t *testing.T) {
	kittyGraphics := uv.KittyGraphicsEvent{}
	for _, tc := range []struct {
		name     string
		answers  []tea.Msg
		graphics string
	}{
		{"nothing yet", nil, ""},
		{"no sentinel yet", []tea.Msg{kittyGraphics}, ""},
		{"kitty", []tea.Msg{kittyGraphics, uv.PrimaryDeviceAttributesEvent{62, 4}}, "OK (kitty)"},
		{"sixel", []tea.Msg{uv.PrimaryDeviceAttributesEvent{62, 4, 22}}, "OK (sixel)"},
		{"neither", []tea.Msg{uv.PrimaryDeviceAttributesEvent{62, 22}}, unsupported},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if p := observeAll(t, tc.answers...); p.graphics != tc.graphics {
				t.Errorf("graphics %q, want %q", p.graphics, tc.graphics)
			}
		})
	}
}

// TestDroppedQueriesIgnored checks the answers to what the screen no longer
// shows, the keyboard and synchronized output, are not taken.
func TestDroppedQueriesIgnored(t *testing.T) {
	for _, msg := range []tea.Msg{
		tea.KeyboardEnhancementsMsg{},
		tea.ModeReportMsg{Mode: ansi.ModeSynchronizedOutput, Value: ansi.ModeSet},
	} {
		if _, ok := (probes{}).observe(msg); ok {
			t.Errorf("%T taken as an answer", msg)
		}
	}
}

func TestTerminalNames(t *testing.T) {
	if p, _ := (probes{term: "xterm"}).observe(tea.EnvMsg{"HOME=/root"}); p.term != "xterm" {
		t.Errorf("an environment without TERM changed it to %q", p.term)
	}
	p := observeAll(t, tea.EnvMsg{"TERM=xterm-ghostty"}, tea.TerminalVersionMsg{Name: "ghostty 1.3.0"})
	if p.term != "xterm-ghostty" || p.version != "ghostty 1.3.0" {
		t.Errorf("term %q, version %q", p.term, p.version)
	}
}

func TestBackground(t *testing.T) {
	for c, want := range map[color.Color]string{color.Black: "dark", color.White: "light"} {
		if p := observeAll(t, tea.BackgroundColorMsg{Color: c}); p.background != want {
			t.Errorf("background %v = %q, want %q", c, p.background, want)
		}
	}
}

func TestOtherMessagesIgnored(t *testing.T) {
	for _, msg := range []tea.Msg{tea.WindowSizeMsg{Width: 1}, tea.KeyPressMsg{Code: 'x'}, nil} {
		if _, ok := (probes{}).observe(msg); ok {
			t.Errorf("%T taken as an answer", msg)
		}
	}
}

func TestHyperlinks(t *testing.T) {
	for _, tc := range []struct{ version, term, want string }{
		{"", "", ""},
		{"", "xterm-kitty", supported},
		{"WezTerm 20240203", "xterm-256color", supported},
		{"", "xterm-256color", unsupported},
		{"", "screen", unsupported},
	} {
		if got := hyperlinks(tc.version, tc.term); got != tc.want {
			t.Errorf("hyperlinks(%q, %q) = %q, want %q", tc.version, tc.term, got, tc.want)
		}
	}
}
