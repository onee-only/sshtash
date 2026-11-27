// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/markdown"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/git"
)

// The README is rendered off the UI goroutine, since glamour can take a
// while on a long document. After every update the screen compares what it
// shows with what it should show (renderCmds) and starts the render that is
// missing; a reply is kept only if it is still wanted. Until it arrives the
// last render stays on screen, so a resize re-wraps the text without
// flashing a placeholder. The file view does the same for a Markdown file
// (see file.Model.Work).

// renderKey identifies a rendering of the README: the revision, at which
// width and for which background. The zero key is nothing.
type renderKey struct {
	id    string
	width int
	dark  bool
}

// readmeRenderedMsg carries the README rendered in the background.
type readmeRenderedMsg struct {
	key renderKey // what was rendered
	out string
	err error
}

// renderReadmeCmd renders raw for key: at key.width columns, in the style
// for key.dark.
func renderReadmeCmd(key renderKey, raw string) tea.Cmd {
	return func() tea.Msg {
		out, err := markdown.Render(raw, key.width, key.dark)
		return readmeRenderedMsg{key: key, out: out, err: err}
	}
}

// renderCmds starts the background work the screen is missing: the README's
// render for the current revision, width and background, and the file
// view's and the diff's jobs.
func (m *Model) renderCmds() tea.Cmd {
	if m.closed {
		return nil
	}
	var readme, fil, dif tea.Cmd
	if want := m.readmeWant(); want != (renderKey{}) && want != m.readmeKey && want != m.readmeDoing {
		m.readmeDoing = want
		readme = renderReadmeCmd(want, m.readmeRaw)
	}
	m.file, fil = m.file.Work()
	m.diff, dif = m.diff.Work()
	return tea.Batch(readme, fil, dif)
}

// readmeWant is what the README tab should show rendered, or the zero key
// when there is no README to render (none, not loaded, or failed to load).
func (m Model) readmeWant() renderKey {
	if m.rev == "" || m.readmeRev != m.rev || !m.readmeFound || m.readmeErr != nil {
		return renderKey{}
	}
	return renderKey{id: m.rev, width: markdown.Width(m.width), dark: m.dark}
}

// applyReadme stores a loaded README; renderCmds then renders it.
func (m *Model) applyReadme(msg readmeLoadedMsg) {
	m.readmeRev = msg.rev
	m.readmeErr = msg.err
	m.readmeFound = msg.found
	m.readmeName = msg.name
	m.readmeRaw = msg.raw
}

// applyReadmeRender shows a rendered README, if it is the one wanted now. A
// new README starts at the top; the same one re-wrapped (a resize, a theme
// change) keeps the reader's place, proportionally.
func (m *Model) applyReadmeRender(msg readmeRenderedMsg) {
	if msg.key != m.readmeWant() {
		return
	}
	frac := 0.0
	if total := m.readme.TotalLineCount(); total > 0 {
		frac = float64(m.readme.YOffset()) / float64(total)
	}
	same := m.readmeKey.id == msg.key.id
	out := msg.out
	if msg.err != nil {
		out = m.styles.dim.Render("Failed to render Markdown:\n" + msg.err.Error())
	}
	m.readmeLines = strings.Split(out, "\n")
	m.readme.SetContentLines(m.readmeLines)
	if same {
		m.readme.SetYOffset(int(frac * float64(m.readme.TotalLineCount())))
	} else {
		m.readme.GotoTop()
	}
	m.readmeKey, m.readmeDoing = msg.key, renderKey{}
}

// readmeView is the rendered README in view, at the viewport's scroll. It is
// cut from the rendered lines directly: they are already wrapped to the
// screen, so the viewport's own View would only wrap and pad them again, at
// a cost glamour's dense styling makes high.
func (m Model) readmeView() string {
	return strings.Join(text.Window(m.readmeLines, m.readme.YOffset(), m.contentH), "\n")
}

// readmeNote is what the README tab shows instead of a rendering, if
// anything: why there is no README to show.
func (m Model) readmeNote() (string, bool) {
	switch {
	case errors.Is(m.readmeErr, git.ErrTooLarge):
		return m.styles.dim.Render(m.readmeName + " is too large to display (" + text.TooLarge + ")."), true
	case m.readmeErr != nil:
		return m.styles.dim.Render("Failed to load README:\n" + m.readmeErr.Error()), true
	case !m.readmeFound:
		return m.styles.dim.Render("This revision has no README."), true
	}
	return "", false
}
