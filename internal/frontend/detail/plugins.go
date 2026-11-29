// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"reflect"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/plugin"
)

// TabMaker makes the plugins' tabs for a repository's screen (see
// pluginhost.Host.Tabs).
type TabMaker func(ctx context.Context, tc plugin.TabContext) []plugin.Tab

// LabelMaker is the plugins' labels of repositories, by Path (see
// pluginhost.Host.Labels).
type LabelMaker func(ctx context.Context, repos []metadata.Repo, v plugin.Viewer) map[string][]plugin.Label

// labelsMsg is the plugins' notes of the repository, as asked for.
type labelsMsg struct{ notes []string }

// WithLabels shows the plugins' notes of the repository, as labels makes
// them for v, by its name.
func (m Model) WithLabels(labels LabelMaker, v plugin.Viewer) Model {
	m.labels, m.viewer = labels, v
	return m
}

// labelsCmd asks the plugins for their notes of the repository.
func (m Model) labelsCmd() tea.Cmd {
	if m.labels == nil {
		return nil
	}
	labels, ctx, repo, v := m.labels, m.ctx, m.repo, m.viewer
	return func() tea.Msg {
		var notes []string
		for _, l := range labels(ctx, []metadata.Repo{repo}, v)[repo.Path] {
			if l.Note != "" {
				notes = append(notes, l.Note)
			}
		}
		return labelsMsg{notes: notes}
	}
}

// tabPlugin is the first plugin tab: the plugin tab i is tabPlugin+i.
const tabPlugin tab = 100

// pluginTab is a plugin's tab on the screen, and the id its replies carry.
type pluginTab struct {
	id  uint64
	tab plugin.Tab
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
func (m Model) WithTabs(newTabs TabMaker, v plugin.Viewer) Model {
	tabs := newTabs(m.ctx, plugin.TabContext{Repo: m.repo, Viewer: v, Theme: m.theme()})
	m.plugins = m.plugins[:0:0]
	for _, t := range tabs {
		m.plugins = append(m.plugins, pluginTab{id: tabIDs.Add(1), tab: t.SetSize(m.maxWidth(), max(m.contentH, 1))})
	}
	return m
}

// theme is the screen's styles, for the plugins' tabs.
func (m Model) theme() plugin.Theme {
	s := m.styles
	return plugin.Theme{
		Dark: m.dark, Note: s.dim, Subject: s.subject, Hash: s.hash, Cursor: s.cursor,
		Rule: s.tabRule, Add: s.diffAdd, Delete: s.diffDelete,
		Path: s.diff.Path, File: s.diff.File, Renamed: s.diff.Renamed, Hunk: s.diff.Hunk, LineNumber: s.diff.LineNumber,
	}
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

// pluginNested is the index of the plugin tab shown, if it is a Nester
// with a view open within it, which esc and q step back from.
func (m Model) pluginNested() (int, bool) {
	i, ok := m.pluginShown()
	if !ok {
		return 0, false
	}
	n, ok := m.plugins[i].tab.(plugin.Nester)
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
// screen's: but RelabelMsg, which is the screen's.
func (m Model) replyToPlugin(msg tabMsg) (Model, tea.Cmd) {
	if _, ok := msg.msg.(plugin.RelabelMsg); ok {
		return m, m.labelsCmd()
	}
	for i, p := range m.plugins {
		if p.id == msg.id {
			return m.updatePlugin(i, msg.msg)
		}
	}
	return m, nil
}

// teaPkg is bubbletea's package: its messages are the runtime's.
var teaPkg = reflect.TypeFor[tea.BatchMsg]().PkgPath()

// cmdType is tea.Cmd's type: the runtime's batches and sequences are
// slices of it.
var cmdType = reflect.TypeFor[tea.Cmd]()

// wrapTab is cmd, a plugin tab's, replying for the tab id alone (tabMsg).
// Batches and sequences are wrapped within, keeping their kind; the
// runtime's other messages (a clipboard to set, a window title) are left
// for it.
func wrapTab(id uint64, cmd tea.Cmd) tea.Cmd {
	if cmd == nil {
		return nil
	}
	return func() tea.Msg {
		msg := cmd()
		if msg == nil {
			return nil
		}
		v := reflect.ValueOf(msg)
		t := v.Type()
		for t.Kind() == reflect.Pointer {
			t = t.Elem()
		}
		if t.PkgPath() != teaPkg {
			return tabMsg{id: id, msg: msg}
		}
		// tea.BatchMsg, and the sequence tea.Sequence makes, whose type
		// is the runtime's own: the same, of the commands wrapped.
		if v.Kind() == reflect.Slice && v.Type().Elem() == cmdType {
			out := reflect.MakeSlice(v.Type(), v.Len(), v.Len())
			for i := range v.Len() {
				c, _ := v.Index(i).Interface().(tea.Cmd)
				out.Index(i).Set(reflect.ValueOf(wrapTab(id, c)))
			}
			return out.Interface()
		}
		return msg
	}
}
