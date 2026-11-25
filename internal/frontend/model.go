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

	"github.com/onee-only/sshtash/internal/frontend/detail"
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

	// Open opens the git reader for a selected repository, used by the detail
	// screen. It is injected by the transport, which knows where repositories
	// live. When nil, activating a repository does nothing.
	Open detail.Opener

	// RemoteAddr returns the clone address shown for a repository (copied with
	// "c" on the detail screen). It is injected by the transport, which knows
	// how it is reachable. When nil, or when it returns "", no address is
	// offered.
	RemoteAddr func(repo metadata.Repo) string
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
	// screenDetail is a single repository's detail view, reached by activating
	// a repository in the index.
	screenDetail
)

// Model is the root Bubble Tea model. It owns the active screen and switches
// between them: TTY diagnostics first, then the repository index.
type Model struct {
	width  int
	height int

	screen screen
	hello  hello.Model
	index  index.Model
	detail detail.Model

	// open produces the git reader for a repository the user activates; nil
	// disables the detail screen. loaded tracks whether detail currently holds
	// a repository's screen.
	open       detail.Opener
	remoteAddr func(repo metadata.Repo) string
	loaded     bool

	// dark is the terminal background as last reported (assumed dark until
	// the terminal answers), used to style rendered markdown.
	dark bool

	tooSmall lipgloss.Style
}

// New builds the root model from the given options.
func New(opts Options) Model {
	svc := opts.Repos

	// The loader bridges the blocking, context-aware service call into the
	// index screen's simple Loader signature. It runs off the UI goroutine
	// inside a tea.Cmd. A background context is used; cancellation on program
	// exit is handled by the Bubble Tea program lifecycle.
	loader := func(opts metadata.ListOptions) ([]metadata.Repo, error) {
		return svc.List(context.Background(), opts)
	}

	return Model{
		width:      opts.Width,
		height:     opts.Height,
		screen:     screenHello,
		hello:      hello.New(opts.Term, opts.Width, opts.Height),
		index:      index.New(loader),
		open:       opts.Open,
		remoteAddr: opts.RemoteAddr,
		dark:       true,
		tooSmall:   lipgloss.NewStyle().Foreground(lipgloss.Color("9")).Align(lipgloss.Center),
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
		// "q" quits from the hello and index screens, except while the
		// index is capturing filter input. The detail screen handles "q"
		// itself, as going back to the index.
		if msg.String() == "q" && m.canQuitOnQ() {
			return m, tea.Quit
		}

	case tea.BackgroundColorMsg:
		// Answer to the hello screen's query; record it for the detail
		// screen's markdown style, then let the hello screen see it too.
		m.dark = msg.IsDark()
		if m.loaded {
			m.detail.SetDark(m.dark)
		}

	case hello.DoneMsg:
		// Advance to the repository index and kick off its initial load now.
		m.screen = screenIndex
		m.index.SetSize(m.width, m.height)
		return m, m.index.Init()

	case index.SelectedMsg:
		return m.openDetail(msg.Repo)

	case detail.BackMsg:
		// Leave the detail view and return to the repository index.
		m.screen = screenIndex
		m.loaded = false
		return m, nil
	}

	return m.updateActive(msg)
}

// openDetail switches to the detail screen for the activated repository. The
// screen opens the repository itself, off the UI goroutine, and reports a
// failure to open in place. Without an opener activation does nothing.
func (m Model) openDetail(repo metadata.Repo) (tea.Model, tea.Cmd) {
	if m.open == nil {
		return m, nil
	}
	var addr string
	if m.remoteAddr != nil {
		addr = m.remoteAddr(repo)
	}
	m.detail = detail.New(repo, m.open, addr, m.dark)
	m.detail.SetSize(m.width, m.height)
	m.screen = screenDetail
	m.loaded = true
	return m, m.detail.Init()
}

// handleResize records the new size and forwards it to both child screens so
// each is laid out correctly whenever it becomes active.
func (m Model) handleResize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.width = msg.Width
	m.height = msg.Height

	// Each screen owns its whole height; the root forwards the full size and
	// does no footer reservation of its own.
	m.index.SetSize(msg.Width, msg.Height)
	if m.loaded {
		m.detail.SetSize(msg.Width, msg.Height)
	}

	var cmds []tea.Cmd
	var cmd tea.Cmd
	m.hello, cmd = m.hello.Update(msg)
	cmds = append(cmds, cmd)
	m.index, cmd = m.index.Update(msg)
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
	case screenDetail:
		m.detail, cmd = m.detail.Update(msg)
	}
	return m, cmd
}

func (m Model) View() tea.View {
	// Guard against terminals too small for any screen to lay out correctly.
	// This takes precedence over whichever screen is active.
	if m.width < minWidth || m.height < minHeight {
		return m.tooSmallView()
	}

	// Each screen owns its own footer. The root only stacks the screen body
	// above the footer and reserves a line for it when one is present. The
	// hello screen has no footer and uses the full height.
	var out string
	switch m.screen {
	case screenHello:
		out = m.hello.View()
	case screenIndex:
		out = m.index.View()
	case screenDetail:
		out = m.detail.View()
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
// the repository index is capturing filter input, where "q" is literal text,
// nor on the detail screen, where "q" returns to the index.
func (m Model) canQuitOnQ() bool {
	switch m.screen {
	case screenIndex:
		return !m.index.IsFiltering()
	case screenDetail:
		return false
	}
	return true
}
