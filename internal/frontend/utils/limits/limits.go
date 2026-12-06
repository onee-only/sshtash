// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package limits is how large what the screens read, and render, may be,
// as the configuration's limits say: given to each view that reads or
// renders.
package limits

import "github.com/onee-only/sshtash/internal/utils/units"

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
}

// TooLarge says how large is too large to display (FileSize).
func (l Limits) TooLarge() string { return "over " + units.Size(l.FileSize).String() }
