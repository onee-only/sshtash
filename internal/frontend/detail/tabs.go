// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	tea "charm.land/bubbletea/v2"
)

// tab identifies which content tab is active.
type tab int

const (
	tabReadme tab = iota
	tabCode
	tabHistory
	tabManage
)

// label is the tab t's display name.
func (m Model) label(t tab) string {
	if i := int(t - tabPlugin); t >= tabPlugin && i < len(m.plugins) {
		return m.plugins[i].tab.Title()
	}
	switch t {
	case tabCode:
		return "Code"
	case tabHistory:
		return "History"
	case tabManage:
		return "Manage"
	default:
		return "README"
	}
}

// cycleTab moves to the next (delta +1) or previous (delta -1) visible tab,
// wrapping around.
func (m Model) cycleTab(delta int) (Model, tea.Cmd) {
	tabs := m.visibleTabs()
	idx := 0
	for i, t := range tabs {
		if t == m.tab {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(tabs)) % len(tabs)
	return m.switchTab(tabs[idx])
}

// switchTab changes the active tab, loading its content for the current
// revision if it has not been loaded yet.
func (m Model) switchTab(t tab) (Model, tea.Cmd) {
	m.tab = t
	cmd := m.ensureTabLoaded()
	return m, cmd
}

// showReadme reports whether the README tab is offered. It is hidden only once
// a load has confirmed the pinned revision has no README, so the default
// README tab does not flicker away while it loads.
func (m Model) showReadme() bool {
	return !m.readme.Absent()
}

// visibleTabs is the ordered list of tabs to show. README is dropped when the
// revision has no README, and a plugin tab while it is hidden (ext.Hider).
func (m Model) visibleTabs() []tab {
	var tabs []tab
	switch {
	case m.uninitialized():
		tabs = []tab{tabCode} // in place of the notice
	case m.showReadme():
		tabs = []tab{tabReadme, tabCode, tabHistory}
	default:
		tabs = []tab{tabCode, tabHistory}
	}
	for i := range m.plugins {
		if !m.pluginHidden(i) {
			tabs = append(tabs, tabPlugin+tab(i))
		}
	}
	if m.manage.Available() {
		tabs = append(tabs, tabManage)
	}
	return tabs
}

// ensureTabLoaded returns a load command for the active tab if its data is not
// already loaded for the pinned revision, or nil if it is (or nothing is
// pinned yet).
func (m *Model) ensureTabLoaded() tea.Cmd {
	if m.rev == "" {
		return nil
	}
	if m.file.IsOpen() {
		var cmd tea.Cmd
		m.file, cmd = m.file.Load(m.git, m.rev)
		return cmd
	}
	switch m.tab {
	case tabReadme:
		var cmd tea.Cmd
		m.readme, cmd = m.readme.Load(m.git, m.rev)
		return cmd
	case tabCode:
		var cmd tea.Cmd
		m.code, cmd = m.code.Load(m.git, m.rev)
		return cmd
	case tabHistory:
		var cmd tea.Cmd
		m.history, cmd = m.history.Load(m.git, m.rev)
		return cmd
	}
	return nil
}
