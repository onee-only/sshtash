// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import tea "charm.land/bubbletea/v2"

// renderCmds starts the background work the screen is missing: the
// README's, the file view's and the diff's jobs (see their Work).
func (m *Model) renderCmds() tea.Cmd {
	if m.closed {
		return nil
	}
	var rdm, fil, dif tea.Cmd
	m.readme, rdm = m.readme.Work()
	m.file, fil = m.file.Work()
	m.diff, dif = m.diff.Work()
	return tea.Batch(rdm, fil, dif)
}
