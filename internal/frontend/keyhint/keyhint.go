// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package keyhint renders key bindings for footers and help panels, so every
// screen sets keys apart from what they do in the same way: the key in bold
// with the terminal's own foreground (readable on dark and light backgrounds),
// its description in a muted gray, and the separator between bindings fainter
// still.
package keyhint

import (
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/util/palette"
)

// Binding is a key (or several, as "↑/k") and what it does.
type Binding struct {
	Key  string
	Desc string
}

// Bind is a Binding of key to desc.
func Bind(key, desc string) Binding { return Binding{Key: key, Desc: desc} }

// Styles is how the parts of a binding are drawn.
type Styles struct {
	Key  lipgloss.Style
	Desc lipgloss.Style
	Sep  lipgloss.Style
}

// DefaultStyles returns the standard key hint styling.
func DefaultStyles() Styles {
	return Styles{
		Key:  lipgloss.NewStyle().Bold(true),
		Desc: lipgloss.NewStyle().Foreground(palette.Subtle),
		Sep:  lipgloss.NewStyle().Foreground(palette.Subtle).Faint(true),
	}
}

// Line renders bindings on one line: "key desc • key desc".
func (s Styles) Line(bs ...Binding) string {
	parts := make([]string, len(bs))
	for i, b := range bs {
		parts[i] = s.Key.Render(b.Key) + " " + s.Desc.Render(b.Desc)
	}
	return strings.Join(parts, s.Sep.Render(" • "))
}

// Column renders bindings one per line, with the keys padded to a common
// width so the descriptions line up.
func (s Styles) Column(bs ...Binding) string {
	w := 0
	for _, b := range bs {
		w = max(w, lipgloss.Width(b.Key))
	}
	lines := make([]string, len(bs))
	for i, b := range bs {
		pad := strings.Repeat(" ", w-lipgloss.Width(b.Key))
		lines[i] = s.Key.Render(b.Key) + pad + "  " + s.Desc.Render(b.Desc)
	}
	return strings.Join(lines, "\n")
}
