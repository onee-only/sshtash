// Package frontend contains the Bubble Tea model for sshtash. It is
// intentionally unaware of its transport: the same model is used when running
// locally over a real terminal (sshtash local) and when served over SSH
// (sshtash serve).
package frontend

import (
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
)

// Options configures a new Model. Transport layers (local terminal / SSH PTY)
// fill these in with whatever information they have available.
type Options struct {
	Term   string
	Width  int
	Height int
}

// Model is the root Bubble Tea model.
type Model struct {
	term    string
	profile string
	width   int
	height  int
	bg      string

	txtStyle  lipgloss.Style
	quitStyle lipgloss.Style
}

// New builds a Model from the given options.
func New(opts Options) Model {
	return Model{
		term:      opts.Term,
		width:     opts.Width,
		height:    opts.Height,
		bg:        "light",
		txtStyle:  lipgloss.NewStyle().Foreground(lipgloss.Color("10")),
		quitStyle: lipgloss.NewStyle().Foreground(lipgloss.Color("8")),
	}
}

func (m Model) Init() tea.Cmd {
	return tea.Batch(
		tea.RequestBackgroundColor,
	)
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.ColorProfileMsg:
		m.profile = msg.String()
	case tea.BackgroundColorMsg:
		if msg.IsDark() {
			m.bg = "dark"
		}
	case tea.WindowSizeMsg:
		m.height = msg.Height
		m.width = msg.Width
	case tea.KeyMsg:
		switch msg.String() {
		case "q", "ctrl+c":
			return m, tea.Quit
		}
	}
	return m, nil
}

func (m Model) View() tea.View {
	s := fmt.Sprintf(
		"Your term is %s\nYour window size is %dx%d\nBackground: %s\nColor Profile: %s",
		m.term, m.width, m.height, m.bg, m.profile,
	)
	v := tea.NewView(m.txtStyle.Render(s) + "\n\n" + m.quitStyle.Render("Press 'q' to quit\n"))
	v.AltScreen = true
	return v
}
