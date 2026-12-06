// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package markdown renders Markdown for the detail screen (the README, and a
// Markdown file shown rendered) in the screen's palette.
package markdown

import (
	"errors"
	"fmt"
	"strings"

	"github.com/charmbracelet/glamour"
	glamourstyles "github.com/charmbracelet/glamour/styles"

	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/utils/units"
)

// Width is the width Markdown is wrapped at on a screen width columns wide:
// the screen less a column on each side.
func Width(width int) int {
	return max(width-2, 1)
}

// ErrTooLarge is returned, wrapped with the size, by Render for Markdown
// over its maxBytes.
var ErrTooLarge = errors.New("too large to render")

// Render renders raw at width columns, in the style for the background.
// Markdown over maxBytes (if positive) is ErrTooLarge, unrendered: glamour
// takes long over a large document, and cannot be stopped once it has
// started.
// Each call builds its own glamour renderer, which is not safe for
// concurrent use, so renders may run side by side. Images are not
// displayed; glamour renders them as their alt text and link.
func Render(raw string, width int, dark bool, maxBytes int64) (string, error) {
	if maxBytes > 0 && int64(len(raw)) > maxBytes {
		return "", fmt.Errorf("%w (over %s)", ErrTooLarge, units.Size(maxBytes))
	}
	// Point glamour at our shared palette by name instead of letting it
	// register its own under the fixed "charm" name, which it does only once
	// per process (so the first background rendered would win for every later
	// session) and which the file view needs to match.
	cfg := glamourstyles.LightStyleConfig
	if dark {
		cfg = glamourstyles.DarkStyleConfig
	}
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = highlight.StyleName(dark)
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return "", err
	}
	out, err := r.Render(raw)
	return strings.TrimRight(out, "\n"), err
}
