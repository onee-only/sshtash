// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	tea "charm.land/bubbletea/v2"
)

// handleKey routes a key press, first to the picker when it is open, then to
// screen-level shortcuts, then to the active tab's content.
func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	// Notes on a missing path or a file without blame last until the next
	// key.
	m.code, m.fileNotice, m.notice = m.code.ClearNote(), "", ""
	if m.picker.IsOpen() {
		var cmd tea.Cmd
		m.picker, cmd = m.picker.Update(msg)
		return m, cmd
	}
	if m.file.Typing() {
		return m.updateFile(msg)
	}
	if m.onManage() && m.manage.Typing() {
		return m.updateManage(msg)
	}
	if i, ok := m.pluginShown(); ok && m.plugins[i].tab.Typing() {
		return m.updatePlugin(i, msg)
	}

	switch msg.String() {
	case "esc", "q": // a step back, the same with either
		if i, ok := m.pluginNested(); ok {
			return m.updatePlugin(i, msg)
		}
		if m.diff.IsOpen() {
			var cmd tea.Cmd
			m.diff, cmd = m.diff.Update(msg)
			return m, cmd
		}
		if m.file.IsOpen() {
			return m.updateFile(msg)
		}
		if len(m.back) > 0 {
			return m.goBack()
		}
		return m.leave()
	case "c":
		return m.copyRemote()
	case "y", "Y":
		return m.copyLink(msg.String() == "Y")
	case "?":
		m.footer = m.footer.Toggle()
		return m, nil
	}
	if m.git == nil {
		return m, nil // still opening, or failed to open
	}
	if m.uninitialized() {
		// Nothing to browse, but the plugins' tabs, a diff one asked for,
		// and the Manage tab, if offered.
		if m.diff.IsOpen() {
			var cmd tea.Cmd
			m.diff, cmd = m.diff.Update(msg)
			return m, cmd
		}
		switch msg.String() {
		case "tab":
			return m.cycleTab(1)
		case "shift+tab":
			return m.cycleTab(-1)
		}
		if m.onManage() {
			return m.updateManage(msg)
		}
		if i, ok := m.pluginShown(); ok {
			return m.updatePlugin(i, msg)
		}
		return m, nil
	}

	if m.diff.IsOpen() {
		var cmd tea.Cmd
		m.diff, cmd = m.diff.Update(msg)
		return m, cmd
	}
	if m.file.IsOpen() {
		if msg.String() == "b" {
			return m.openPicker()
		}
		return m.updateFile(msg)
	}

	switch msg.String() {
	case "tab":
		return m.cycleTab(1)
	case "shift+tab":
		return m.cycleTab(-1)
	case "b":
		return m.openPicker()
	}
	if m.onManage() {
		return m.updateManage(msg)
	}
	if i, ok := m.pluginShown(); ok {
		return m.updatePlugin(i, msg)
	}
	if m.rev == "" {
		return m, nil // no revision to browse yet
	}
	return m.handleContentKey(msg)
}

// copyRemote copies the remote address to the clipboard. The action is bound to
// a key (there is no on-screen button); it is a no-op when no address is known.
func (m Model) copyRemote() (Model, tea.Cmd) {
	if m.remoteAddr == "" {
		return m, nil
	}
	return m, tea.SetClipboard(m.remoteAddr)
}

// handleContentKey routes navigation keys to the active tab.
func (m Model) handleContentKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch m.tab {
	case tabReadme:
		var cmd tea.Cmd
		m.readme, cmd = m.readme.Update(msg)
		return m, cmd
	case tabCode:
		var cmd tea.Cmd
		m.code, cmd = m.code.Update(msg)
		return m, cmd
	case tabHistory:
		var cmd tea.Cmd
		m.history, cmd = m.history.Update(msg)
		return m, cmd
	}
	return m, nil
}

// paste hands what was pasted to what keys are typed into, as handleKey
// does: the picker's hash box, the file's find, the Manage tab's form, or
// a plugin tab's input. Anything else takes nothing.
func (m Model) paste(msg tea.PasteMsg) (Model, tea.Cmd) {
	switch {
	case m.picker.IsOpen():
		var cmd tea.Cmd
		m.picker, cmd = m.picker.Update(msg)
		return m, cmd
	case m.file.Typing():
		return m.updateFile(msg)
	case m.onManage() && m.manage.Typing():
		return m.updateManage(msg)
	}
	if i, ok := m.pluginShown(); ok && m.plugins[i].tab.Typing() {
		return m.updatePlugin(i, msg)
	}
	return m, nil
}
