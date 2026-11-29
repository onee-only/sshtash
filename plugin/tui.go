// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin

import (
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
)

// TabContext is what a repository's screen tells the tabs it makes.
type TabContext struct {
	// Repo is the repository the screen shows.
	Repo Repo
	// Viewer is who is looking.
	Viewer Viewer
	// Theme is the screen's styles, for a tab to look of a piece with it.
	Theme Theme
}

// Viewer is who is looking at a screen.
type Viewer struct {
	// Admin is whether it is the admin: anyone else may see public
	// repositories only, and nothing of the private ones.
	Admin bool
}

// Theme is the styles of a repository's screen.
type Theme struct {
	// Dark is whether the terminal's background is dark, as known when the
	// tab was made; a tea.BackgroundColorMsg tells it of a change.
	Dark bool

	Note    lipgloss.Style // muted text: notes, empty states, labels
	Subject lipgloss.Style // a commit's subject
	Hash    lipgloss.Style // a commit's hash
	Cursor  lipgloss.Style // a list's cursor
	Rule    lipgloss.Style // a rule across the screen
	Add     lipgloss.Style // something added, or good
	Delete  lipgloss.Style // something removed, or failed

	// The diff's own (see DiffView).
	Path       lipgloss.Style // a file's path, open
	File       lipgloss.Style // a file's path, listed
	Renamed    lipgloss.Style // a renamed file's letter
	Hunk       lipgloss.Style // a hunk's "@@" header
	LineNumber lipgloss.Style // the gutter
}

// Hint is a key and what it does, for the key hints at the bottom.
type Hint = keyhint.Binding

// Bind is a Hint.
func Bind(key, desc string) Hint { return keyhint.Bind(key, desc) }

// Tab is a tab of a repository's screen, after its own (README, Code,
// History), before Manage. It is a value: each call returns the tab as it
// is after it. It is shown in an empty repository too, which has no
// revision to tell it of (RevMsg).
//
// The screen keeps its keys: tab and shift+tab move between tabs, b opens
// the branch picker, c copies the clone address, ? folds the hints, and
// esc and q step back (but in a tab that is Nested, see Nester); the tab
// has the others. While it Typing, it has every key.
//
// What a tab's commands reply comes back to that tab alone, a batch's and
// a sequence's too: a tab is not told other tabs' or the screen's
// messages, but for tea.BackgroundColorMsg and RevMsg.
type Tab interface {
	// Init is the tab's first command, run as the screen opens.
	Init() tea.Cmd
	// Title is the tab's name, in the tab bar.
	Title() string
	// SetSize sets the size the tab is drawn at.
	SetSize(width, height int) Tab
	// Update handles a key, or a reply.
	Update(msg tea.Msg) (Tab, tea.Cmd)
	// View draws the tab, height lines of width cells at most.
	View() string
	// Hints are the tab's key hints.
	Hints() []Hint
	// Typing reports whether the tab takes every key: a text input of it
	// has the cursor.
	Typing() bool
}

// Nester is a Tab with views within it, a list's item opened, say, that
// esc and q step back from: while it is Nested, they are its, not the
// screen's.
type Nester interface {
	Tab
	Nested() bool
}

// RevMsg tells the tabs of the revision the screen shows, when it pins one:
// Commit is its commit's hash.
type RevMsg struct{ Commit string }

// Label is what a plugin says of a repository, where it is shown: Tag, a
// word, by its name in the index, as "(mirror)"; Note by its name on its
// screen, as "Mirror of https://…". Either may be "".
type Label struct {
	Tag  string
	Note string
}

// RelabelMsg, a tab's reply, has the screen ask the plugins for its
// repository's labels again: the tab changed what they say.
type RelabelMsg struct{}
