// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package repos

// SetIDs makes m draw its ids from next, for tests.
func (m *Manager) SetIDs(next func() string) { m.newID = next }
