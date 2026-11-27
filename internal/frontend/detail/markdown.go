// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/glamour"
	glamourstyles "github.com/charmbracelet/glamour/styles"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/git"
)

// Markdown (the README, and a Markdown file shown rendered) is rendered off
// the UI goroutine, since glamour can take a while on a long document. After
// every update the screen compares what it shows with what it should show
// (renderCmds) and starts the renders that are missing; a reply is kept only
// if it is still wanted. Until it arrives the last render stays on screen, so
// a resize re-wraps the text without flashing a placeholder.

// markdownRenderedMsg carries Markdown rendered in the background.
type markdownRenderedMsg struct {
	key renderKey // what was rendered
	out string
	err error
}

// renderMarkdownCmd renders raw for key: at key.width columns, in the style for
// key.dark. Each render builds its own glamour renderer, which is not safe for
// concurrent use.
func renderMarkdownCmd(key renderKey, raw string) tea.Cmd {
	return func() tea.Msg {
		r, err := newMarkdownRenderer(key.width, key.dark)
		if err != nil {
			return markdownRenderedMsg{key: key, err: err}
		}
		out, err := r.Render(raw)
		return markdownRenderedMsg{key: key, out: strings.TrimRight(out, "\n"), err: err}
	}
}

// newMarkdownRenderer is a glamour renderer for a width and background.
// Images are not displayed; glamour renders them as their alt text and link.
func newMarkdownRenderer(width int, dark bool) (*glamour.TermRenderer, error) {
	// Point glamour at our shared palette by name instead of letting it
	// register its own under the fixed "charm" name, which it does only once
	// per process (so the first background rendered would win for every later
	// session) and which the file view needs to match.
	cfg := glamourstyles.LightStyleConfig
	if dark {
		cfg = glamourstyles.DarkStyleConfig
	}
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = highlight.StyleName(dark)
	return glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(width),
	)
}

// markdownText is a render's output, or a note on why it failed.
func markdownText(st styles, msg markdownRenderedMsg) string {
	if msg.err != nil {
		return st.dim.Render("Failed to render Markdown:\n" + msg.err.Error())
	}
	return msg.out
}

// markdownWidth is the width Markdown is wrapped at: the screen less a column
// on each side.
func (m Model) markdownWidth() int {
	return max(m.width-2, 1)
}

// renderCmds starts the background work the screen is missing: the README's
// and the open file's Markdown renders, and the open file's highlight, each
// for the current revision, width and background. A leftover highlight for
// something no longer shown is cancelled.
func (m *Model) renderCmds() tea.Cmd {
	if m.closed {
		return nil
	}
	var cmds []tea.Cmd
	if want := m.readmeWant(); want != (renderKey{}) && want != m.readmeKey && want != m.readmeDoing {
		m.readmeDoing = want
		cmds = append(cmds, renderMarkdownCmd(want, m.readmeRaw))
	}
	if want := m.fileMarkdownWant(); want != (renderKey{}) && want != m.file.mdKey && want != m.file.mdDoing {
		m.file.mdDoing = want
		cmds = append(cmds, renderMarkdownCmd(want, m.file.raw))
	}
	want := m.highlightWant()
	switch {
	case want == m.file.color || want == (renderKey{}):
		if m.highlighting != (renderKey{}) {
			m.stopHighlight()
		}
	case want != m.highlighting:
		cmds = append(cmds, m.highlightCmd())
	}
	switch blame := m.blameWant(); {
	case blame == "" || m.file.blamed:
		if m.blaming != "" {
			m.stopBlame()
		}
	case blame != m.blaming:
		cmds = append(cmds, m.blameCmd())
	}
	var work tea.Cmd
	m.diff, work = m.diff.Work()
	cmds = append(cmds, work)
	return tea.Batch(cmds...)
}

// readmeWant is what the README tab should show rendered, or the zero key
// when there is no README to render (none, not loaded, or failed to load).
func (m Model) readmeWant() renderKey {
	if m.rev == "" || m.readmeRev != m.rev || !m.readmeFound || m.readmeErr != nil {
		return renderKey{}
	}
	return renderKey{id: m.rev, width: m.markdownWidth(), dark: m.dark}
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
func (m *Model) applyReadmeRender(msg markdownRenderedMsg) {
	if msg.key != m.readmeWant() {
		return
	}
	frac := 0.0
	if total := m.readme.TotalLineCount(); total > 0 {
		frac = float64(m.readme.YOffset()) / float64(total)
	}
	same := m.readmeKey.id == msg.key.id
	m.readmeLines = strings.Split(markdownText(m.styles, msg), "\n")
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
