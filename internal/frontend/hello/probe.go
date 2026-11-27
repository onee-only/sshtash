// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package hello

import (
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"
)

// Capability results, as the screen shows them. "" means still pending.
const (
	supported   = "OK"
	unsupported = "NO SUPPORT"
)

// probes is what the terminal has told about itself so far, in answer to the
// queries Init sends. Every field starts empty, for still pending.
type probes struct {
	term         string // TERM
	version      string // the terminal's own name and version
	background   string // "dark" | "light"
	colorProfile string

	// graphics and keyboard are decided when the primary device attributes
	// report arrives (the sentinel that follows their queries); sync by the
	// mode report.
	graphics string // "OK (kitty)" | "OK (sixel)" | unsupported
	keyboard string // supported | unsupported
	sync     string // supported | unsupported

	// kittyGraphics and kittyKeyboard record whether the terminal answered
	// the respective query before the sentinel.
	kittyGraphics bool
	kittyKeyboard bool
}

// observe returns p updated by msg. ok is false when msg answers none of the
// queries, and p is returned as it was.
func (p probes) observe(msg tea.Msg) (_ probes, ok bool) {
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		p.colorProfile = msg.String()
	case tea.BackgroundColorMsg:
		p.background = "light"
		if msg.IsDark() {
			p.background = "dark"
		}
	case tea.EnvMsg:
		// The TERM known at construction is empty in local mode (and merely
		// the pty-req value over SSH); the environment Bubble Tea reports at
		// startup is the authoritative value in both transports.
		if term := msg.Getenv("TERM"); term != "" {
			p.term = term
		}
	case tea.TerminalVersionMsg:
		p.version = msg.Name
	case uv.KittyGraphicsEvent:
		// The terminal answered the Kitty graphics query: it speaks the
		// Kitty graphics protocol.
		p.kittyGraphics = true
	case tea.KeyboardEnhancementsMsg:
		// The terminal answered the Kitty keyboard query.
		p.kittyKeyboard = true
		p.keyboard = supported
	case uv.PrimaryDeviceAttributesEvent:
		// The sentinel: every probe sent before it has had its chance to
		// reply.
		switch {
		case p.kittyGraphics:
			p.graphics = "OK (kitty)"
		case slices.Contains(msg, 4): // attribute 4 is Sixel graphics
			p.graphics = "OK (sixel)"
		default:
			p.graphics = unsupported
		}
		if !p.kittyKeyboard {
			p.keyboard = unsupported
		}
	case tea.ModeReportMsg:
		if msg.Mode != ansi.ModeSynchronizedOutput {
			return p, false
		}
		p.sync = supported
		if msg.Value.IsNotRecognized() {
			p.sync = unsupported
		}
	default:
		return p, false
	}
	return p, true
}

// hyperlinks guesses OSC 8 hyperlink support from the terminal's names: its
// self-reported version and TERM. Unlike graphics or keyboard, OSC 8 has no
// query to probe, so this is a best-effort allowlist of terminals known to
// render hyperlinks. A terminal absent from it is reported unsupported even
// if it renders them, and one whose name is not known yet as still pending.
func hyperlinks(version, term string) string {
	name := strings.ToLower(version + " " + term)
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
			return supported
		}
	}
	return unsupported
}
