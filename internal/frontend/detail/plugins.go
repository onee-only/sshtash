// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// TabMaker makes the plugins' tabs for a repository's screen (see
// host.Host.Tabs).
type TabMaker func(ctx context.Context, tc ext.TabContext) []ext.Tab

// LabelMaker is the plugins' labels of repositories, by Path (see
// host.Host.Labels).
type LabelMaker func(ctx context.Context, repos []metadata.Repo, v access.Viewer) map[string][]ext.Label

// SectionMaker makes the plugins' sections of a repository's Manage tab
// (see host.Host.Sections).
type SectionMaker func(ctx context.Context, tc ext.TabContext) []ext.Section

// WithSections shows the plugins' sections of the repository, as sections
// makes them, on the Manage tab: if it is offered (WithEditor, first), to
// the admin.
func (m Model) WithSections(sections SectionMaker) Model {
	if m.manage.Available() {
		tc := ext.TabContext{
			Repo:   m.repo,
			Viewer: access.Viewer{Admin: true},
			Theme:  m.theme(),
		}
		m.manage = m.manage.WithSections(sections(m.ctx, tc)).SetSize(m.maxWidth(), max(m.contentH, 1))
	}
	return m
}

// Relabeled is a command waiting for the plugins to say their labels
// changed, replying msg once they have; nothing once ctx is done (see
// host.Host.Relabeled).
type Relabeled func(ctx context.Context, msg tea.Msg) tea.Cmd

// labelsMsg is the plugins' notes of the repository, as asked for.
type labelsMsg struct {
	id    uint64
	notes []string
}

// relabeledMsg: the plugins' labels may have changed.
type relabeledMsg struct{}

// WithLabels shows the plugins' notes of the repository, as labels makes
// them for v, by its name, asked for again each time relabeled says they
// changed (nil for never).
func (m Model) WithLabels(labels LabelMaker, relabeled Relabeled, v access.Viewer) Model {
	m.labels.maker, m.labels.relabeled, m.labels.viewer = labels, relabeled, v
	return m
}

// relabelCmd waits for the plugins' labels to change.
func (m Model) relabelCmd() tea.Cmd {
	if m.labels.maker == nil || m.labels.relabeled == nil {
		return nil
	}
	return m.labels.relabeled(m.ctx, relabeledMsg{})
}

// labelsCmd asks the plugins for their notes of the repository.
func (m *Model) labelsCmd() tea.Cmd {
	if m.labels.maker == nil {
		return nil
	}
	id := track(&m.req.labels)
	labels, ctx, repo, v := m.labels.maker, m.ctx, m.repo, m.labels.viewer
	return func() tea.Msg {
		var notes []string
		for _, l := range labels(ctx, []metadata.Repo{repo}, v)[repo.Path] {
			if l.Note != "" {
				notes = append(notes, l.Note)
			}
		}
		return labelsMsg{
			id:    id,
			notes: notes,
		}
	}
}

// tabPlugin is the first plugin tab: the plugin tab i is tabPlugin+i.
const tabPlugin tab = 100

// pluginTab is a plugin's tab on the screen, and the id its replies carry.
type pluginTab struct {
	id  uint64
	tab ext.Tab
}

// tabMsg is a reply to a command of the plugin tab id, for it alone.
type tabMsg struct {
	id  uint64
	msg tea.Msg
}

// tabIDs numbers the plugin tabs, process-wide, so that a reply for
// another screen's tab is no tab's here.
var tabIDs atomic.Uint64

// WithTabs offers the plugins' tabs, as newTabs makes them for the repository
// and v, after the screen's own.
func (m Model) WithTabs(newTabs TabMaker, v access.Viewer) Model {
	tabs := newTabs(m.ctx, ext.TabContext{
		Repo:   m.repo,
		Viewer: v,
		Theme:  m.theme(),
	})
	m.plugins = m.plugins[:0:0]
	for _, t := range tabs {
		m.plugins = append(m.plugins, pluginTab{
			id:  tabIDs.Add(1),
			tab: t.SetSize(m.maxWidth(), max(m.contentH, 1)),
		})
	}
	return m
}

// theme is the screen's styles, for the plugins' tabs.
func (m Model) theme() ext.Theme {
	s := m.styles
	return ext.Theme{
		Dark:    m.dark,
		Note:    s.dim,
		Subject: s.subject,
		Hash:    s.hash,
		Cursor:  s.cursor,
		Rule:    s.tabRule,
		Add:     s.diffAdd,
		Delete:  s.diffDelete,
		Hunk:    s.diff.Hunk,
	}
}

// pluginHidden reports whether the plugin tab i is hidden (ext.Hider).
func (m Model) pluginHidden(i int) bool {
	h, ok := m.plugins[i].tab.(ext.Hider)
	return ok && h.Hidden()
}

// unhide shows another tab if the one shown is a plugin's that is
// hidden: the one before it, or else the first.
func (m Model) unhide() (Model, tea.Cmd) {
	i := int(m.tab - tabPlugin)
	if m.tab < tabPlugin || i >= len(m.plugins) || !m.pluginHidden(i) {
		return m, nil
	}
	tabs := m.visibleTabs()
	to := tabs[0]
	for _, t := range tabs {
		if t != tabManage && t < m.tab { // Manage is last, numbered first
			to = t
		}
	}
	return m.switchTab(to)
}

// pluginShown is the index of the plugin tab shown, if one is: active, with
// no file, diff or picker over it.
func (m Model) pluginShown() (int, bool) {
	i := int(m.tab - tabPlugin)
	if m.tab < tabPlugin || i >= len(m.plugins) || m.file.IsOpen() || m.diff.IsOpen() || m.picker.IsOpen() {
		return 0, false
	}
	return i, true
}

// pluginLinked is the index of the plugin tab a link is to: the one shown,
// or the one under the diff it asked for (ext.DiffMsg).
func (m Model) pluginLinked() (int, bool) {
	i := int(m.tab - tabPlugin)
	if m.tab >= tabPlugin && i < len(m.plugins) && m.diff.Fixed() && !m.file.IsOpen() && !m.picker.IsOpen() {
		return i, true
	}
	return m.pluginShown()
}

// pluginNested is the index of the plugin tab shown, if it is a Nester
// with a view open within it, which esc and q step back from.
func (m Model) pluginNested() (int, bool) {
	i, ok := m.pluginShown()
	if !ok {
		return 0, false
	}
	n, ok := m.plugins[i].tab.(ext.Nester)
	return i, ok && n.Nested()
}

// updatePlugin hands msg to the plugin tab i.
func (m Model) updatePlugin(i int, msg tea.Msg) (Model, tea.Cmd) {
	// A copy: the screen is a value, and its copies share the slice.
	m.plugins = append(m.plugins[:0:0], m.plugins...)
	p := &m.plugins[i]
	var cmd tea.Cmd
	p.tab, cmd = p.tab.Update(msg)
	return m, wrapTab(p.id, cmd)
}

// toPlugins hands msg to every plugin tab.
func (m Model) toPlugins(msg tea.Msg) (Model, tea.Cmd) {
	if len(m.plugins) == 0 {
		return m, nil
	}
	cmds := make([]tea.Cmd, len(m.plugins))
	for i := range m.plugins {
		m, cmds[i] = m.updatePlugin(i, msg)
	}
	return m, tea.Batch(cmds...)
}

// replyToPlugin hands a reply to the tab it is for, if it is one of this
// screen's.
func (m Model) replyToPlugin(msg tabMsg) (Model, tea.Cmd) {
	for i, p := range m.plugins {
		if p.id == msg.id {
			switch r := msg.msg.(type) { // the screen's
			case ext.GotoMsg:
				return m.gone(i, r), nil
			case ext.DiffMsg:
				return m.openTabDiff(i, r)
			}
			return m.updatePlugin(i, msg.msg)
		}
	}
	return m, nil
}

// wrapTab is cmd, a plugin tab's, replying for the tab id alone (tabMsg).
// Batches and sequences are wrapped within, keeping their kind; the
// runtime's other messages (a clipboard to set, the window's size asked
// for) are left for it.
func wrapTab(id uint64, cmd tea.Cmd) tea.Cmd {
	return teacmd.Leaves(cmd, func(c tea.Cmd) tea.Msg {
		msg := c()
		if msg == nil || teacmd.Runtime(msg) {
			return msg
		}
		return tabMsg{
			id:  id,
			msg: msg,
		}
	})
}
