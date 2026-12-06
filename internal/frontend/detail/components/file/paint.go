// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file

import (
	"context"
	"path"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/markdown"
	"github.com/onee-only/sshtash/internal/frontend/utils/job"
)

// Work starts the background jobs the file as shown is missing (its
// rendering, its highlight and its blame) and cancels those it no longer
// needs.
func (m Model) Work() (Model, tea.Cmd) {
	var cmds []tea.Cmd
	// One render at a time (see markdown.Renders).
	cmds = append(cmds, m.renders.Start(m.ctx, m.renderWant(), m.mdKey, m.raw))
	switch want := m.paintWant(); {
	case want == m.color || want == (key{}):
		m.stopPaint()
	case want != m.painting:
		cmds = append(cmds, m.startPaint(want))
	}
	switch want := m.blameWant(); {
	case want == "" || m.blamed:
		m.stopBlame()
	case want != m.blaming:
		cmds = append(cmds, m.startBlame(want))
	}
	return m, tea.Batch(cmds...)
}

// paintWant is what the file should be painted for: itself on the current
// background, or the zero key when it is not to be highlighted.
func (m Model) paintWant() key {
	if !m.loaded() || m.kind != browse.Text || m.lexer == nil {
		return key{}
	}
	return key{
		id:   m.key,
		dark: m.dark,
	}
}

// startPaint highlights the file for want in the background.
func (m *Model) startPaint(want key) tea.Cmd {
	m.stopPaint()
	var ctx context.Context
	m.paintJob, ctx = job.Start(m.ctx)
	m.painting = want
	paint, lexer, lines, id := m.highlight, m.lexer, m.lines, m.paintJob.ID()
	return func() tea.Msg {
		painted, err := paint(ctx, lexer, lines, want.dark)
		return paintedMsg{
			job:   id,
			key:   want,
			lines: painted,
			err:   err,
		}
	}
}

// stopPaint cancels the running highlight, if any: the user has moved to
// another file, revision or background, so its result would be dropped.
func (m *Model) stopPaint() {
	m.paintJob.Stop()
	m.painting = key{}
}

// applyPaint shows the painted lines, keeping the scroll position. A failed
// highlight leaves the file plain, and is not tried again.
func (m *Model) applyPaint(msg paintedMsg) {
	if msg.key != m.paintWant() {
		return
	}
	m.stopPaint() // done; releases the context
	m.colored, m.color = msg.lines, msg.key
	m.layout(true)
}

// renderWant is what the file's rendered Markdown should be, or the zero key
// when it is not shown rendered.
func (m Model) renderWant() markdown.Key {
	if !m.loaded() || !m.rendered || !m.markdown() {
		return markdown.Key{}
	}
	return markdown.Key{
		ID:    m.key,
		Width: markdown.Width(m.width),
		Dark:  m.dark,
	}
}

// applyRender shows the rendered Markdown, if it is for the file as shown
// now.
func (m *Model) applyRender(msg markdown.RenderedMsg) {
	if msg.Key != m.renderWant() {
		return
	}
	m.md, m.mdKey = msg.Out, msg.Key
	if msg.Err != nil {
		m.md = m.styles.Note.Render("Failed to render Markdown:\n" + msg.Err.Error())
	}
	m.layout(true)
}

// isMarkdown reports whether a file at p is Markdown, by its extension.
func isMarkdown(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// markdown reports whether the file can be shown rendered.
func (m Model) markdown() bool {
	return m.kind == browse.Text && isMarkdown(m.path)
}
