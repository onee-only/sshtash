// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package ext is what the screen opens to the plugins: their tabs on a
// repository's screen, the diffs those have it show (DiffMsg), the changes
// they wait for (Signal), and what plugins label repositories with and
// set of them on the Manage tab. What else of the screen a tab may use is
// in internal/frontend/utils (keyhint, job, cursor and widget).
package ext

import (
	"context"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// TabContext is what a repository's screen tells the tabs it makes.
type TabContext struct {
	// Repo is the repository the screen shows.
	Repo metadata.Repo
	// Viewer is who is looking.
	Viewer access.Viewer
	// Theme is the screen's styles, for a tab to look of a piece with it.
	Theme Theme
}

// Theme is the styles of a repository's screen. The zero Theme is
// unstyled.
type Theme struct {
	// Dark is whether the terminal's background is dark, as known when the
	// tab was made; a tea.BackgroundColorMsg tells it of a change.
	Dark bool

	// Note is muted text: notes, empty states, labels.
	Note lipgloss.Style
	// Subject is a commit's subject, or a heading.
	Subject lipgloss.Style
	// Hash is a commit's hash.
	Hash lipgloss.Style
	// Cursor is a list's cursor.
	Cursor lipgloss.Style
	// Rule is a rule across the screen.
	Rule lipgloss.Style
	// Add is something added, or good; Delete something removed, or
	// failed.
	Add, Delete lipgloss.Style
	// Hunk is a diff's "@@" header.
	Hunk lipgloss.Style
}

// Tab is a tab of a repository's screen, after its own (README, Code,
// History), before Manage. It is a value: each call returns the tab as it
// is after it. It is shown in an empty repository too, which has no
// revision to tell it of (RevMsg).
//
// The screen keeps its keys: tab and shift+tab move between tabs, b opens
// the branch picker, c copies the clone address, y and Y a link to what is
// shown (see Linker), ? folds the hints, and esc and q step back (but in a
// tab that is Nested, see Nester); the tab has the others. While it
// Typing, it has every key: a text input of it has the cursor, or it asks
// a question its next key answers.
//
// What a tab's commands reply comes back to that tab alone, a batch's and
// a sequence's too: a tab is not told other tabs' or the screen's
// messages, but for tea.BackgroundColorMsg, RevMsg and RenamedMsg.
//
// Its methods run on the screen's goroutine, and must not block: the
// session waits on each, with no way to cut it short. What takes time is
// done in its commands, which must return once the context it was made in
// (the screen's, which ends as the screen closes) is done. A panic, in a
// method or a command, ends the session, as one of the screen's own does.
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
	Hints() []keyhint.Binding
	// Typing reports whether the tab takes every key: a text input of it
	// has the cursor, or it asks a question its next key answers.
	Typing() bool
}

// Nester is a Tab with views within it, a list's item opened, say, that
// esc and q step back from: while it is Nested, they are its, not the
// screen's.
type Nester interface {
	Tab
	Nested() bool
}

// Linker is a Tab with items an address names (see address.Item), which it
// can open: "ssh -t host repo:3" opens the repository's screen, and on it
// the tab whose item 3 is.
type Linker interface {
	Tab
	// Goto has the tab open it, if it is the tab's: ok, the tab finds out,
	// and a command of it replies GotoMsg once it knows, which the screen
	// is told, not the tab; else the tab is unchanged, and has nothing to
	// reply. Every Linker of the screen is asked, as it opens.
	Goto(it address.Item) (t Tab, cmd tea.Cmd, ok bool)
	// Link is the item the tab shows, as an address names it raw (with
	// Patch, if what it shows has patches to apply); the zero Item for
	// none.
	Link() address.Item
}

// GotoMsg is what a Linker replies to Goto: Found, the item is the tab's,
// open, and the screen shows the tab.
type GotoMsg struct{ Found bool }

// RevMsg tells the tabs of the revision the screen shows, when it pins one:
// Commit is its commit's hash.
type RevMsg struct{ Commit string }

// RenamedMsg tells the tabs the repository was saved, renamed perhaps: Repo
// is it as it is now. Its Path does not change; its Name and the rest may.
type RenamedMsg struct{ Repo metadata.Repo }

// Label is what a plugin says of a repository, where it is shown: Tag, a
// word, by its name in the index, as "(mirror)"; Note by its name on its
// screen, as "Mirror of https://…". Either may be "".
type Label struct {
	Tag  string
	Note string
}

// Setting is a plugin's setting of a repository, on its Manage tab: one of
// some choices, which the admin switches between and saves.
type Setting struct {
	// Name is its heading, as "Mail".
	Name string
	// Choices are what it may be, in the order they are switched through.
	Choices []Choice
	// Get is the choice it is, by its Value. It is called off the screen,
	// as the tab opens; until it answers, the setting is not changed.
	Get func(ctx context.Context) (string, error)
	// Set makes it the choice value; an error, shown, says why it was not.
	// It is called off the screen.
	Set func(ctx context.Context, value string) error
}

// Choice is one of what a Setting may be: Value is how Get and Set say it,
// Name how the tab shows it, and Note what it means, shown under it.
type Choice struct {
	Value, Name, Note string
}
