// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package index implements the repository index screen. It wraps a bubbles
// list.Model and is responsible only for presentation: the actual repository
// listing is provided via a Loader so the same screen works whether repos come
// from disk, a database, or a test fixture.
//
// The structure follows soft-serve's selection page (list + custom item +
// custom delegate) but is deliberately smaller: no tabs, readme pane, or
// access control, which can be layered on later.
package index

import (
	"strings"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/metadata"
)

// Loader returns the repositories to display, ordered as requested. It runs
// inside a tea.Cmd, off the UI goroutine, so it may do blocking I/O.
type Loader func(order metadata.OrderBy) ([]metadata.Repo, error)

// maxListWidth caps how wide the repository list is allowed to grow. On wider
// terminals the list block is centered within the available space rather than
// stretching edge to edge, which keeps rows readable.
const maxListWidth = 88

// reposLoadedMsg is emitted when the Loader finishes.
type reposLoadedMsg struct {
	repos []metadata.Repo
	err   error
}

// SelectedMsg is emitted when the user activates a repository (presses enter).
// The parent model can use this to push a detail view.
type SelectedMsg struct {
	Repo metadata.Repo
}

// Model is the repository listing screen.
type Model struct {
	loader Loader
	styles styles

	list    list.Model
	loading bool
	err     error
	order   metadata.OrderBy

	width  int
	height int
}

// New builds a repo list screen backed by loader.
func New(loader Loader) Model {
	st := defaultStyles()

	l := list.New(nil, newDelegate(st), 0, 0)
	// The title line is composed by Model (name on the left, sort indicator on
	// the right), so the list's own title style is a passthrough and its left
	// indent is dropped so the title sits flush with the content.
	l.Styles.Title = lipgloss.NewStyle()
	l.Styles.TitleBar = l.Styles.TitleBar.PaddingLeft(0)
	l.SetShowStatusBar(false)
	l.SetShowHelp(true)
	l.SetFilteringEnabled(true)
	l.DisableQuitKeybindings() // the parent model owns quitting

	m := Model{
		loader:  loader,
		styles:  st,
		list:    l,
		loading: true,
	}
	m.refreshTitle()
	return m
}

// titleReserve is the width the bubbles list keeps for its (always hidden)
// spinner and status-message gap on the title line. The composed title is kept
// this many cells short of the list width so the list does not truncate the
// right-aligned sort indicator.
const titleReserve = 3

// refreshTitle rebuilds the list's title line: the "Repositories" heading on
// the left and the current sort indicator right-aligned to the list width.
func (m *Model) refreshTitle() {
	heading := m.styles.title.Render("Repositories")
	sortInfo := m.styles.sort.Render("sort: " + orderLabel(m.order))

	width := m.listWidth() - titleReserve
	gap := width - lipgloss.Width(heading) - lipgloss.Width(sortInfo)
	if gap < 1 {
		// Not enough room for the sort indicator; show the heading alone.
		m.list.Title = heading
		return
	}
	m.list.Title = heading + strings.Repeat(" ", gap) + sortInfo
}

// Init kicks off the initial repository load.
func (m Model) Init() tea.Cmd {
	return m.loadCmd()
}

// loadCmd runs the loader off the UI goroutine, loading in the current order.
func (m Model) loadCmd() tea.Cmd {
	loader := m.loader
	order := m.order
	return func() tea.Msg {
		repos, err := loader(order)
		return reposLoadedMsg{repos: repos, err: err}
	}
}

// IsFiltering reports whether the user is currently typing a filter query, in
// which case the parent model should not treat keys like "q" as commands.
func (m Model) IsFiltering() bool {
	return m.list.FilterState() == list.Filtering
}

// SetSize resizes the screen and its inner list. The list itself is capped at
// maxListWidth; any extra terminal width is used by View to center the list.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.list.SetSize(m.listWidth(), height)
	m.refreshTitle()
}

// listWidth is the width the inner list is laid out at: the available width,
// capped at maxListWidth.
func (m Model) listWidth() int {
	if m.width < maxListWidth {
		return m.width
	}
	return maxListWidth
}

// Update handles messages for the list screen.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case reposLoadedMsg:
		m.loading = false
		m.err = msg.err
		if msg.err == nil {
			items := make([]list.Item, len(msg.repos))
			for i, r := range msg.repos {
				items[i] = item{repo: r}
			}
			return m, m.list.SetItems(items)
		}
		return m, nil

	case tea.KeyPressMsg:
		// Do not steal keys while the user is typing a filter.
		if m.list.FilterState() != list.Filtering {
			switch msg.String() {
			case "enter":
				if it, ok := m.list.SelectedItem().(item); ok {
					return m, func() tea.Msg { return SelectedMsg{Repo: it.repo} }
				}
			case "r":
				m.loading = true
				return m, m.loadCmd()
			case "o":
				m.order = nextOrder(m.order)
				m.refreshTitle()
				m.loading = true
				return m, m.loadCmd()
			}
		}
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

// View renders the list, or a loading/empty/error state. The rendered content
// is always centered within the screen's full width.
func (m Model) View() string {
	var body string
	switch {
	case m.loading:
		body = m.styles.empty.Render("Loading repositories…")
	case m.err != nil:
		body = m.styles.empty.Render("Failed to load repositories:\n" + m.err.Error())
	case len(m.list.Items()) == 0:
		body = lipgloss.JoinVertical(
			lipgloss.Left,
			m.list.Title,
			m.styles.empty.Render("No repositories found.\nPress r to refresh."),
		)
	default:
		body = m.list.View()
	}
	return m.center(body)
}

// center horizontally centers body within the screen width. body is laid out at
// listWidth, so any extra width becomes equal left/right margins.
func (m Model) center(body string) string {
	if m.width <= 0 {
		return body
	}
	return lipgloss.PlaceHorizontal(m.width, lipgloss.Center, body)
}

// nextOrder cycles to the next ordering. With two orderings it simply toggles.
func nextOrder(o metadata.OrderBy) metadata.OrderBy {
	if o == metadata.OrderByUpdate {
		return metadata.OrderByCreated
	}
	return metadata.OrderByUpdate
}

// orderLabel is the human label for an ordering.
func orderLabel(o metadata.OrderBy) string {
	if o == metadata.OrderByCreated {
		return "created"
	}
	return "updated"
}
