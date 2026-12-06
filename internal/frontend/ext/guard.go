// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package ext

import (
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// Recover calls fn, a call of what (as "tab View"), recovering from a
// panic in it, which it reports (and logs, say).
type Recover func(what string, fn func()) (panicked bool)

// guardedTab is a plugin's tab as the screen has it: a panic in it, in a
// method or in a command, is recovered from, and the tab has failed. A
// failed tab, and every copy of it, is called no more: it shows that it
// failed, and has no keys.
type guardedTab struct {
	recover Recover
	tab     Tab
	title   string
	failed  *atomic.Bool
	note    string // what it shows, failed
}

// tabFailed is what a command of a tab that panicked replies, for the tab
// to know it failed.
type tabFailed struct{}

var (
	_ Nester = guardedTab{}
	_ Linker = guardedTab{}
)

// Guard is t, its panics recovered from by recover, as guardedTab says,
// styled as tc has it: its title is title, if its own Title panics.
func Guard(t Tab, tc TabContext, title string, recover Recover) Tab {
	g := guardedTab{
		recover: recover,
		tab:     t,
		title:   title,
		failed:  new(atomic.Bool),
		note:    tc.Theme.Delete.Render("This tab failed, and stopped: sshtash's log says why."),
	}
	g.call("Title", func() { g.title = t.Title() })
	return g
}

// Failed reports whether t is a tab Guard made that has failed: it is
// called no more, and so answers nothing it was asked (see Linker.Goto).
func Failed(t Tab) bool {
	g, ok := t.(guardedTab)
	return ok && g.failed.Load()
}

// call calls fn, a call of the tab's, unless it has failed; it reports
// whether fn returned.
func (g guardedTab) call(what string, fn func()) bool {
	if g.failed.Load() {
		return false
	}
	if g.recover("tab "+what, fn) {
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

func (g guardedTab) SetSize(width, height int) Tab {
	var t Tab
	if g.call("SetSize", func() { t = g.tab.SetSize(width, height) }) && t != nil {
		g.tab = t
	}
	return g
}

func (g guardedTab) Update(msg tea.Msg) (Tab, tea.Cmd) {
	if _, ok := msg.(tabFailed); ok {
		g.failed.Store(true)
		return g, nil
	}
	var t Tab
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

func (g guardedTab) Hints() []keyhint.Binding {
	var h []keyhint.Binding
	g.call("Hints", func() { h = g.tab.Hints() })
	return h
}

func (g guardedTab) Typing() bool {
	var typing bool
	g.call("Typing", func() { typing = g.tab.Typing() })
	return typing
}

func (g guardedTab) Nested() bool {
	n, ok := g.tab.(Nester)
	if !ok {
		return false
	}
	var nested bool
	g.call("Nested", func() { nested = n.Nested() })
	return nested
}

func (g guardedTab) Goto(it address.Item) (Tab, tea.Cmd, bool) {
	l, ok := g.tab.(Linker)
	if !ok {
		return g, nil, false
	}
	var t Tab
	var c tea.Cmd
	if !g.call("Goto", func() { t, c, ok = l.Goto(it) }) || !ok {
		return g, nil, false
	}
	if t != nil {
		g.tab = t
	}
	if c == nil {
		c = func() tea.Msg { return GotoMsg{} } // it found nothing to find out
	}
	return g, g.cmd(c), true
}

func (g guardedTab) Link() address.Item {
	l, ok := g.tab.(Linker)
	if !ok {
		return address.Item{}
	}
	var it address.Item
	g.call("Link", func() { it = l.Link() })
	return it
}
