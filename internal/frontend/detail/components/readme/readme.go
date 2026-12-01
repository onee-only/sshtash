// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package readme is the detail screen's README tab: the README at the root
// of the pinned revision, rendered as Markdown.
//
// The README is read off the UI goroutine, and rendered off it too, since
// glamour can take a while on a long document. After every update the
// screen calls Work, which compares what the tab shows with what it should
// show and starts the render that is missing; a reply is kept only if it is
// still wanted. Until it arrives the last render stays on screen, so a
// resize re-wraps the text without flashing a placeholder, and keeps the
// reader's place.
//
// A revision without a README is told to the screen (AbsentMsg), which
// hides the tab.
package readme

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/markdown"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/git"
)

// AbsentMsg tells the screen the revision shown has no README.
type AbsentMsg struct{ Rev string }

// Styles are the tab's styles.
type Styles struct {
	Note lipgloss.Style // notes in place of the README
}

// jobs numbers the loads, process-wide, so a reply meant for another copy
// of the tab never matches.
var jobs atomic.Uint64

// key identifies a rendering: the revision, at which width and for which
// background. The zero key is nothing.
type key struct {
	rev   string
	width int
	dark  bool
}

// loadedMsg is a README as read.
type loadedMsg struct {
	job    uint64
	rev    string
	readme browse.Readme
	err    error
}

// renderedMsg is a README as rendered.
type renderedMsg struct {
	job uint64
	key key
	out string
	err error
}

// Model is the README tab. Its zero value is not usable; build it with New.
type Model struct {
	ctx    context.Context
	styles Styles

	width, height int
	dark          bool

	rev string // the revision asked for ("" = none)
	job uint64 // the load in flight (0 = none)

	// The README read, and the revision it is for ("" = none).
	loaded string
	readme browse.Readme
	err    error

	// The rendering shown, its lines (also in the viewport, which scrolls
	// them), and the rendering in flight.
	vp      viewport.Model
	lines   []string
	shown   key
	doing   key
	doingAt uint64 // its job
}

// New builds the tab, whose loads run in ctx.
func New(ctx context.Context, st Styles) Model {
	return Model{ctx: ctx, styles: st, width: 1, height: 1, vp: viewport.New()}
}

// SetSize sets the width and height of the tab's content area; Work then
// re-renders for the width.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.vp.SetWidth(m.width)
	m.vp.SetHeight(m.height)
	return m
}

// SetDark sets the terminal's background; Work then re-renders for it.
func (m Model) SetDark(dark bool) Model {
	m.dark = dark
	return m
}

// Load reads the README of rev through r, unless it is read or being read
// already.
func (m Model) Load(r browse.Reader, rev string) (Model, tea.Cmd) {
	switch {
	case rev == "", rev == m.rev && m.job != 0:
		return m, nil
	case rev == m.loaded:
		m.rev, m.job = rev, 0
		return m, nil
	}
	m.rev, m.job = rev, jobs.Add(1)
	ctx, job := m.ctx, m.job
	return m, func() tea.Msg {
		readme, err := browse.ReadReadme(ctx, r, rev)
		return loadedMsg{job: job, rev: rev, readme: readme, err: err}
	}
}

// Reset forgets the revision asked for, for the screen to pin another: the
// load in flight is dropped. The rendering shown stays until the next one
// replaces it.
func (m Model) Reset() Model {
	m.rev, m.job = "", 0
	return m
}

// Absent reports whether the revision asked for is known to have no README.
// While it is being read, it is not.
func (m Model) Absent() bool {
	return m.rev != "" && m.loaded == m.rev && m.readme.Name == ""
}

// Update handles the replies to the tab's loads and renders, and scrolls on
// keys.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if msg.job != m.job || m.job == 0 {
			return m, nil
		}
		m.job = 0
		m.loaded, m.readme, m.err = msg.rev, msg.readme, msg.err
		if m.Absent() {
			rev := m.rev
			return m, func() tea.Msg { return AbsentMsg{Rev: rev} }
		}
	case renderedMsg:
		if msg.job != m.doingAt || m.doingAt == 0 {
			return m, nil // another tab's
		}
		m.doing, m.doingAt = key{}, 0
		m.apply(msg)
	case tea.KeyPressMsg:
		m.scroll(msg.String())
	}
	return m, nil
}

// scroll scrolls for key, as the file and diff views do; the rendering is
// wrapped to the screen, so there is no scrolling sideways. Other keys are
// not the tab's: the viewport's own (d for half a page, h and l) would
// shadow the screen's.
func (m *Model) scroll(key string) {
	vp := &m.vp
	switch key {
	case "up", "k":
		vp.ScrollUp(1)
	case "down", "j":
		vp.ScrollDown(1)
	case "pgup":
		vp.PageUp()
	case "pgdown":
		vp.PageDown()
	case "ctrl+u":
		vp.HalfPageUp()
	case "ctrl+d":
		vp.HalfPageDown()
	case "g", "home":
		vp.GotoTop()
	case "G", "end":
		vp.GotoBottom()
	}
}

// Work starts the rendering the tab is missing, if any, unless one is
// under way.
func (m Model) Work() (Model, tea.Cmd) {
	want := m.want()
	// One at a time: a resize asks for a render at every width it passes
	// through, and a render cannot be stopped. Once the one in flight is
	// done, the width wanted then is rendered.
	if want == (key{}) || want == m.shown || m.doing != (key{}) {
		return m, nil
	}
	m.doing, m.doingAt = want, jobs.Add(1)
	raw, job := m.readme.Raw, m.doingAt
	return m, func() tea.Msg {
		out, err := markdown.Render(raw, want.width, want.dark)
		return renderedMsg{job: job, key: want, out: out, err: err}
	}
}

// want is what the tab should show rendered, or the zero key when there is
// nothing to render (no README, not read yet, or failed to read).
func (m Model) want() key {
	if m.rev == "" || m.loaded != m.rev || m.readme.Name == "" || m.err != nil {
		return key{}
	}
	return key{rev: m.rev, width: markdown.Width(m.width), dark: m.dark}
}

// apply shows a rendering, if it is the one wanted now. A new README starts
// at the top; the same one re-wrapped (a resize, a theme change) keeps the
// reader's place, proportionally.
func (m *Model) apply(msg renderedMsg) {
	if msg.key != m.want() {
		return
	}
	frac := 0.0
	if total := m.vp.TotalLineCount(); total > 0 {
		frac = float64(m.vp.YOffset()) / float64(total)
	}
	out := msg.out
	switch {
	case errors.Is(msg.err, markdown.ErrTooLarge):
		// Shown as the text it is.
		out = m.styles.Note.Render(m.readme.Name+" is "+msg.err.Error()+"; shown as text.") + "\n\n" +
			strings.Join(text.Lines(m.readme.Raw), "\n")
	case msg.err != nil:
		out = m.styles.Note.Render("Failed to render Markdown:\n" + msg.err.Error())
	}
	m.lines = strings.Split(out, "\n")
	m.vp.SetContentLines(m.lines)
	if m.shown.rev == msg.key.rev {
		m.vp.SetYOffset(int(frac * float64(m.vp.TotalLineCount())))
	} else {
		m.vp.GotoTop()
	}
	m.shown = msg.key
}

// View renders the tab, exactly as tall as the height set. The rendering is
// cut from its lines directly: they are already wrapped to the screen, so
// the viewport's own View would only wrap and pad them again, at a cost
// glamour's dense styling makes high.
func (m Model) View() string {
	if note, ok := m.note(); ok {
		return text.Fit(m.styles.Note.Render(note), m.height)
	}
	return text.Fit(strings.Join(text.Window(m.lines, m.vp.YOffset(), m.height), "\n"), m.height)
}

// note is what the tab shows instead of the rendering, if anything.
func (m Model) note() (string, bool) {
	switch {
	case m.rev == "" || m.loaded != m.rev:
		return "Loading…", true
	case errors.Is(m.err, git.ErrTooLarge):
		return m.readme.Name + " is too large to display (" + browse.TooLarge + ").", true
	case m.err != nil:
		return "Failed to load README:\n" + m.err.Error(), true
	case m.readme.Name == "":
		return "This revision has no README.", true
	case m.shown.rev != m.rev:
		return "Rendering…", true
	}
	return "", false
}
