// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost

import (
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
	"github.com/onee-only/sshtash/plugin"
)

// guardedTab is a plugin's tab as the screen has it: a panic in it, in a
// method or in a command, is recovered from and logged, as the hooks' are,
// and the tab has failed. A failed tab, and every copy of it, is called no
// more: it shows that it failed, and has no keys.
type guardedTab struct {
	p      *running
	tab    plugin.Tab
	title  string
	failed *atomic.Bool
	note   string // what it shows, failed
}

// tabFailed is what a command of a tab that panicked replies, for the tab
// to know it failed.
type tabFailed struct{}

var (
	_ plugin.Nester = guardedTab{}
	_ plugin.Linker = guardedTab{}
)

// guard is t, guarded, styled as tc has it.
func (p *running) guard(t plugin.Tab, tc plugin.TabContext) plugin.Tab {
	g := guardedTab{
		p: p, tab: t, title: p.name, failed: new(atomic.Bool),
		note: tc.Theme.Delete.Render("This tab failed, and stopped: sshtash's log says why."),
	}
	g.call("Title", func() { g.title = t.Title() })
	return g
}

// call calls fn, a call of the tab's, unless it has failed; it reports
// whether fn returned.
func (g guardedTab) call(what string, fn func()) bool {
	if g.failed.Load() {
		return false
	}
	if g.p.recovered("tab "+what, fn) {
		g.failed.Store(true)
		return false
	}
	return true
}

// cmd is c, each command of it run guarded.
func (g guardedTab) cmd(c tea.Cmd) tea.Cmd {
	return teacmd.Leaves(c, func(c tea.Cmd) tea.Msg {
		var msg tea.Msg
		if !g.call("command", func() { msg = c() }) {
			return tabFailed{}
		}
		return msg
	})
}

func (g guardedTab) Init() tea.Cmd {
	var c tea.Cmd
	g.call("Init", func() { c = g.tab.Init() })
	return g.cmd(c)
}

func (g guardedTab) Title() string { return g.title }

func (g guardedTab) SetSize(width, height int) plugin.Tab {
	var t plugin.Tab
	if g.call("SetSize", func() { t = g.tab.SetSize(width, height) }) && t != nil {
		g.tab = t
	}
	return g
}

func (g guardedTab) Update(msg tea.Msg) (plugin.Tab, tea.Cmd) {
	if _, ok := msg.(tabFailed); ok {
		g.failed.Store(true)
		return g, nil
	}
	var t plugin.Tab
	var c tea.Cmd
	if g.call("Update", func() { t, c = g.tab.Update(msg) }) && t != nil {
		g.tab = t
	}
	return g, g.cmd(c)
}

func (g guardedTab) View() string {
	var v string
	if !g.call("View", func() { v = g.tab.View() }) {
		return g.note
	}
	return v
}

func (g guardedTab) Hints() []plugin.Hint {
	var h []plugin.Hint
	g.call("Hints", func() { h = g.tab.Hints() })
	return h
}

func (g guardedTab) Typing() bool {
	var typing bool
	g.call("Typing", func() { typing = g.tab.Typing() })
	return typing
}

func (g guardedTab) Nested() bool {
	n, ok := g.tab.(plugin.Nester)
	if !ok {
		return false
	}
	var nested bool
	g.call("Nested", func() { nested = n.Nested() })
	return nested
}

func (g guardedTab) Goto(it plugin.Item) (plugin.Tab, tea.Cmd, bool) {
	l, ok := g.tab.(plugin.Linker)
	if !ok {
		return g, nil, false
	}
	var t plugin.Tab
	var c tea.Cmd
	if !g.call("Goto", func() { t, c, ok = l.Goto(it) }) || !ok {
		return g, nil, false
	}
	if t != nil {
		g.tab = t
	}
	return g, g.cmd(c), true
}

func (g guardedTab) Link() plugin.Item {
	l, ok := g.tab.(plugin.Linker)
	if !ok {
		return plugin.Item{}
	}
	var it plugin.Item
	g.call("Link", func() { it = l.Link() })
	return it
}
