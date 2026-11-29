// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin

// Reset empties the registry, and opens it again, for a test to register
// in.
func Reset() {
	registry.Lock()
	defer registry.Unlock()
	registry.plugins, registry.closed = nil, false
}
