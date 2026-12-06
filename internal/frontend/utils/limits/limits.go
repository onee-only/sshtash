// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package limits is how large what the screens read, and render, may be,
// as the configuration's limits say, and how much of it a session does at
// once: given to each view that reads or renders.
package limits

import (
	"github.com/onee-only/sshtash/internal/utils/slots"
	"github.com/onee-only/sshtash/internal/utils/units"
)

// Limits are how large what the screens read, and renders, may be:
// each unbounded at 0.
type Limits struct {
	// FileSize caps how large a README or a file is read, or a file
	// diffed; a larger one is reported (git.ErrTooLarge) instead of being
	// read into memory.
	//
	// At the default, 1 MiB, a file's find (find.Hits, in the file view's
	// syncFind) and a diff's lines (the diff view's lines) are built on the
	// UI goroutine, as they are fast enough there; much more, and the
	// screen waits on them.
	FileSize int64
	// RenderSize caps how large Markdown is rendered (markdown.Render), or
	// text highlighted (highlight.Highlight).
	RenderSize int64
	// Renders are how many Markdown renders a session runs at once, its
	// screens', and those it left, together: a render cannot be stopped,
	// and a session that opens screen after screen would have them pile
	// up. Nil runs any.
	Renders *slots.Slots
}

// TooLarge says that name is too large to display, and how large that is
// (FileSize): "README.md is too large to display (over 1 MiB)."
func (l Limits) TooLarge(name string) string {
	return name + " is too large to display (over " + units.Size(l.FileSize).String() + ")."
}
