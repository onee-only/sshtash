// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package frontend contains the root Bubble Tea model for sshtash. It is
// intentionally unaware of its transport: the same model is used when running
// locally over a real terminal (sshtash local) and when served over SSH
// (sshtash serve).
package frontend

import (
	"context"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/hello"
	"github.com/onee-only/sshtash/internal/frontend/index"
	"github.com/onee-only/sshtash/internal/metadata"
)

// Options configures a new Model. Transport layers (local terminal / SSH PTY)
// fill these in with whatever information they have available.
type Options struct {
	Term   string
	Width  int
	Height int

	// Repos is the metadata service used to list repositories. It is injected
	// so the frontend depends only on the service, not on how repository
	// metadata is stored.
	Repos *metadata.Service
}

const (
	// minWidth and minHeight are the smallest terminal the UI is designed
	// for. Below either, every screen is replaced by a "too small" notice so
	// screens never render into a space that would garble their layout.
	minWidth  = 80
	minHeight = 24
)

// screen identifies which child screen is currently active.
type screen int

const (
	// screenHello is the TTY diagnostics screen shown first.
	screenHello screen = iota
	// screenIndex is the repository index, reached by pressing enter on the
	// hello screen.
	screenIndex
)

// Model is the root Bubble Tea model. It owns the active screen and switches
// between them: TTY diagnostics first, then the repository index.
type Model struct {
	width  int
	height int

	screen screen
	hello  hello.Model
	index  index.Model

	footer     lipgloss.Style
	tooSmall   lipgloss.Style
	showFooter bool
}

// New builds the root model from the given options.
func New(opts Options) Model {
	svc := opts.Repos

	// The loader bridges the blocking, context-aware service call into the
	// index screen's simple Loader signature. It runs off the UI goroutine
	// inside a tea.Cmd. A background context is used; cancellation on program
	// exit is handled by the Bubble Tea program lifecycle.
	loader := func(order metadata.OrderBy) ([]metadata.Repo, error) {
		return svc.List(context.Background(), metadata.ListOptions{OrderBy: order})
	}

	return Model{
		width:      opts.Width,
		height:     opts.Height,
		screen:     screenHello,
		hello:      hello.New(opts.Term, opts.Width, opts.Height),
		index:      index.New(loader),
		footer:     lipgloss.NewStyle().Foreground(lipgloss.Color("8")).Padding(0, 1),
		tooSmall:   lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Align(lipgloss.Center),
		showFooter: true,
	}
}

// Init starts the diagnostics screen (terminal capability queries). The
// repository index is intentionally not initialized yet: its loader runs only
// once the user advances past diagnostics.
func (m Model) Init() tea.Cmd {
	return m.hello.Init()
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.handleResize(msg)

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		// "q" quits, except while the index is capturing filter input.
		if msg.String() == "q" && m.canQuitOnQ() {
			return m, tea.Quit
		}

	case hello.DoneMsg:
		// Advance to the repository index and kick off its initial load now.
		m.screen = screenIndex
		m.index.SetSize(m.width, m.contentHeight())
		return m, m.index.Init()

	case index.SelectedMsg:
		// Placeholder: a repo detail screen will be pushed here later.
		return m, nil
	}

	return m.updateActive(msg)
}

// handleResize records the new size and forwards it to both child screens so
// each is laid out correctly whenever it becomes active.
func (m Model) handleResize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.width = msg.Width
	m.height = msg.Height

	inner := msg
	inner.Height = m.contentHeight()

	m.index.SetSize(inner.Width, inner.Height)

	var cmds []tea.Cmd
	var cmd tea.Cmd
	m.hello, cmd = m.hello.Update(inner)
	cmds = append(cmds, cmd)
	m.index, cmd = m.index.Update(inner)
	cmds = append(cmds, cmd)
	return m, tea.Batch(cmds...)
}

// updateActive forwards a message to whichever screen is currently active.
func (m Model) updateActive(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.screen {
	case screenHello:
		m.hello, cmd = m.hello.Update(msg)
	case screenIndex:
		m.index, cmd = m.index.Update(msg)
	}
	return m, cmd
}

func (m Model) View() tea.View {
	// Guard against terminals too small for any screen to lay out correctly.
	// This takes precedence over whichever screen is active.
	if m.width < minWidth || m.height < minHeight {
		return m.tooSmallView()
	}

	var (
		body string
		hint string
	)
	switch m.screen {
	case screenHello:
		body = m.hello.View()
		hint = "enter continue • q quit"
	case screenIndex:
		body = m.index.View()
		hint = "↑/↓ move • / filter • enter open • o sort • r refresh • q quit"
	}

	out := body
	if m.showFooter {
		out = lipgloss.JoinVertical(lipgloss.Left, body, m.footer.Render(hint))
	}

	v := tea.NewView(out)
	v.AltScreen = true
	return v
}

// tooSmallView renders a centered notice telling the user to enlarge their
// terminal, shown whenever the window is below the minimum size.
func (m Model) tooSmallView() tea.View {
	msg := fmt.Sprintf(
		"Terminal too small\nNeed at least %d×%d, have %d×%d\nPlease enlarge the window.",
		minWidth, minHeight, m.width, m.height,
	)
	body := lipgloss.Place(
		m.width, m.height,
		lipgloss.Center, lipgloss.Center,
		m.tooSmall.Render(msg),
	)

	v := tea.NewView(body)
	v.AltScreen = true
	return v
}

// canQuitOnQ reports whether the "q" key should quit. It must not quit while
// the repository index is capturing filter input, where "q" is literal text.
func (m Model) canQuitOnQ() bool {
	if m.screen == screenIndex {
		return !m.index.IsFiltering()
	}
	return true
}

// contentHeight is the height available to the active screen, reserving a line
// for the footer when it is shown.
func (m Model) contentHeight() int {
	if m.showFooter {
		return m.height - 1
	}
	return m.height
}
