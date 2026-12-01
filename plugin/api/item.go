// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package api

import "strconv"

// Item is a plugin's item of a repository, as an address names it after the
// repository's name: ":3" is item 3, an issue or a patch, say, and
// ":3.patch" its patches alone. Which plugin's it is, the plugin that has
// it says (see tui.Linker and plugin.Hooks.Export).
type Item struct {
	Num   int
	Patch bool
}

// IsZero reports whether it is no item.
func (it Item) IsZero() bool { return it == Item{} }

// String is it as an address has it, after the ":".
func (it Item) String() string {
	s := strconv.Itoa(it.Num)
	if it.Patch {
		s += ".patch"
	}
	return s
}
