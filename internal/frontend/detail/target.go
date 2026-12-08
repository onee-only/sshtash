// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"fmt"
	"net/url"
	"slices"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// Target is where an address has the screen open (see address.Target): at
// a revision, a path in it, or a plugin's item; the zero Target opens it as
// it opens.
type Target struct {
	Rev  string
	Path string
	Item address.Item
}

// goal is where the screen is still to get to of its Target: each part is
// cleared once it is reached, or found not to be there.
type goal struct {
	rev  string
	path string
	item address.Item
	// asked are the plugin tabs, by id, still finding out whether item is
	// theirs; found, one said it is.
	asked []uint64
	found bool
}

type (
	// revFoundMsg is the revision the Target names, found.
	revFoundMsg struct {
		id  uint64
		rev string
		ref git.Ref
		err error
	}
	// pathFoundMsg is the Target's path, found at rev: its entry, or the
	// nearest directory rev has, if it has nothing there.
	pathFoundMsg struct {
		id        uint64
		rev, path string
		entry     git.TreeEntry
		missing   bool
		dir       string
	}
)

// WithTarget has the screen open at t.
func (m Model) WithTarget(t Target) Model {
	m.goal = goal{
		rev:  t.Rev,
		path: t.Path,
		item: t.Item,
	}
	if t.Path != "" {
		m.tab = tabCode // not the README, for a moment
	}
	return m
}

// findRevCmd finds the revision rev names.
func (m *Model) findRevCmd(rev string) tea.Cmd {
	id := track(&m.req.find)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		ref, err := git.FindRev(ctx, g, rev)
		return revFoundMsg{
			id:  id,
			rev: rev,
			ref: ref,
			err: err,
		}
	}
}

// revFound selects the revision the Target names, or, if there is none,
// what the screen would have, saying so.
func (m Model) revFound(msg revFoundMsg) (Model, tea.Cmd) {
	if msg.id != m.req.find {
		return m, nil
	}
	m.goal.rev = ""
	if msg.err == nil {
		return m.selectRef(msg.ref)
	}
	m, cmd := m.selectDefault()
	why := "no such revision"
	switch {
	case errors.Is(msg.err, git.ErrAmbiguous):
		why = "the prefix of more than one commit's hash"
	case !errors.Is(msg.err, git.ErrResolve):
		why = msg.err.Error()
	}
	m.notice = msg.rev + ": " + why
	if m.ref.Name != "" {
		m.notice += ", showing " + m.ref.Name
	}
	return m, cmd
}

// selectDefault selects the revision the screen opens at: HEAD's, or, if
// HEAD leads to no commit, the first branch's or tag's.
func (m Model) selectDefault() (Model, tea.Cmd) {
	if m.head.ref.Full != "" {
		return m.selectRef(m.head.ref)
	}
	return m.fallbackRef()
}

// findPathCmd finds the Target's path at the revision pinned, the first
// time one is.
func (m *Model) findPathCmd() tea.Cmd {
	if m.goal.path == "" || m.goal.rev != "" {
		return nil
	}
	p, rev, ctx, g := m.goal.path, m.rev, m.ctx, m.git
	m.goal.path = ""
	id := track(&m.req.path)
	return func() tea.Msg {
		msg := pathFoundMsg{
			id:   id,
			rev:  rev,
			path: p,
		}
		e, err := git.Locate(ctx, g, rev, p)
		if err == nil {
			msg.entry = e
			return msg
		}
		// Not there, or not to be read: the nearest directory that is,
		// with a note on the path.
		msg.missing = true
		msg.dir, _, _ = browse.NearestDir(ctx, g, rev, browse.ParentDir(p))
		return msg
	}
}

// pathFound shows the Target's path: a directory on the Code tab, a file
// in the file view, and a path the revision does not have as the Code tab
// shows one.
func (m Model) pathFound(msg pathFoundMsg) (Model, tea.Cmd) {
	if msg.id != m.req.path || msg.rev != m.rev {
		return m, nil // another revision since
	}
	m.tab = tabCode
	switch {
	case msg.missing:
		m.code = m.code.ShowMissing(msg.dir, msg.path)
	case msg.entry.Kind == git.EntryDir:
		m.code = m.code.Show(msg.path, "")
	default:
		m.code = m.code.Show(browse.ParentDir(msg.path), msg.path)
		m.file = m.file.OpenEntry(msg.entry, m.rev)
	}
	cmd := m.ensureTabLoaded()
	return m, cmd
}

// gotoItem asks the plugin tabs to open the Target's item, as the screen
// opens.
func (m *Model) gotoItem() tea.Cmd {
	if m.goal.item.IsZero() {
		return nil
	}
	var cmds []tea.Cmd
	for i := range m.plugins {
		l, ok := m.plugins[i].tab.(ext.Linker)
		if !ok || m.pluginHidden(i) {
			continue
		}
		t, cmd, ok := l.Goto(m.goal.item)
		m.plugins[i].tab = t
		if !ok || cmd == nil {
			continue // it has nothing to answer with
		}
		m.goal.asked = append(m.goal.asked, m.plugins[i].id)
		cmds = append(cmds, wrapTab(m.plugins[i].id, cmd))
	}
	if len(m.goal.asked) == 0 {
		m.noItem()
	}
	return tea.Batch(cmds...)
}

// gone is the plugin tab i's answer to Goto: if it has the item, it is
// shown; if none has, the screen says so. A tab answers once: what more it
// says is not heard, nor what a tab not asked says.
func (m Model) gone(i int, msg ext.GotoMsg) Model {
	id := m.plugins[i].id
	if !slices.Contains(m.goal.asked, id) {
		return m
	}
	m.goal.asked = slices.DeleteFunc(slices.Clone(m.goal.asked), func(a uint64) bool { return a == id })
	switch {
	case msg.Found && !m.goal.found:
		m.goal.found = true
		m.tab = tabPlugin + tab(i)
	case len(m.goal.asked) == 0 && !m.goal.found:
		m.noItem()
	}
	return m
}

// noItem says the Target's item is not there.
func (m *Model) noItem() {
	m.notice = fmt.Sprintf("%s:%d: nothing has that number", m.repo.Name, m.goal.item.Num)
}

// link is the address of what the screen shows, pinned to the commit
// shown: raw, as it is written raw, else as it is shown.
func (m Model) link(raw bool) address.Target {
	t := address.Target{
		Repo: m.repo.Name,
		Raw:  raw,
	}
	if i, ok := m.pluginLinked(); ok {
		if l, ok := m.plugins[i].tab.(ext.Linker); ok {
			if it := l.Link(); !it.IsZero() {
				if !raw {
					it.Patch = false // the thread, shown
				}
				t.Item = it
				return t
			}
		}
	}
	if m.rev != "" {
		t.Rev = m.rev
	}
	switch {
	case m.file.IsOpen():
		t.Path = m.file.Path()
	case m.tab == tabCode && !m.diff.IsOpen():
		t.Path = m.code.Place().Dir
	}
	return t
}

// copyLink copies the command that has what the screen shows, raw (Y) or
// shown (y), from the server the clone address names; a no-op without one.
func (m Model) copyLink(raw bool) (Model, tea.Cmd) {
	u, err := url.Parse(m.remoteAddr)
	if m.remoteAddr == "" || err != nil || u.Host == "" {
		return m, nil
	}
	cmd := m.link(raw).Command(u.Host)
	m.notice = "Copied: " + cmd
	return m, tea.SetClipboard(cmd)
}
