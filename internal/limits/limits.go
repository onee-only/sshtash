// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package limits is how much of its work sshtash does at once, and how
// large what it reads to show may be: the configuration's [limits] (see
// config.Limits), set as sshtash starts, before any of it is done, and each
// its default until then.
package limits

import (
	"runtime"
	"strconv"
	"sync/atomic"
)

// Limits are the limits.
type Limits struct {
	// Work is how many blames and diffs are computed at once, Fetches how
	// many fetches are served (and files written raw) at once, and Pushes
	// how many pushes are received at once: each kind waits for slots of
	// its own (see internal/slots).
	Work, Fetches, Pushes int
	// OpenRepositories is how many repositories are kept open, each with
	// what was read of it cached (see git.Pool).
	OpenRepositories int
	// FileSize is how large a file is read to be shown or diffed, or a
	// README to be rendered; a larger one is said to be too large.
	FileSize int64
	// RenderSize is how large Markdown is rendered, or text highlighted:
	// larger, it is shown as it is.
	RenderSize int64
	// RenameLimit is how many files a diff may add and delete for renames
	// among them to be found by their content, as git's diff.renameLimit.
	RenameLimit int
}

// Default is the limits nothing sets: half the CPUs for the blames and
// diffs, and as many for the fetches.
func Default() Limits {
	half := max(1, runtime.GOMAXPROCS(0)/2)
	return Limits{
		Work: half, Fetches: half, Pushes: 2, OpenRepositories: 32,
		FileSize: 1 << 20, RenderSize: 256 << 10, RenameLimit: 1000,
	}
}

var current atomic.Pointer[Limits]

// Get is the limits set, or Default.
func Get() Limits {
	if l := current.Load(); l != nil {
		return *l
	}
	return Default()
}

// Set sets the limits, as sshtash starts: the slots are made as they are
// first waited for, of the numbers set then.
func Set(l Limits) { current.Store(&l) }

// Bytes is n bytes for a person to read: "1 MiB", "256 KiB", "100 bytes".
func Bytes(n int64) string {
	for _, u := range []struct {
		name string
		size int64
	}{{"GiB", 1 << 30}, {"MiB", 1 << 20}, {"KiB", 1 << 10}} {
		if n >= u.size && n%u.size == 0 {
			return strconv.FormatInt(n/u.size, 10) + " " + u.name
		}
	}
	return strconv.FormatInt(n, 10) + " bytes"
}
