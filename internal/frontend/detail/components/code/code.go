// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package code is the detail screen's Code tab: a directory of the pinned
// revision's tree, under a breadcrumb of its path.
//
// Listings are read off the UI goroutine; a reply is kept only if it is for
// the listing asked for last. A directory the revision does not have is
// replaced by its nearest ancestor that it does, with a note saying so
// (until the screen clears it, on the next key) and the cursor on the way to
// the missing one.
//
// The tab talks to the screen through messages: choosing a file asks the
// screen to open it (OpenMsg), and d asks for the diff of the revision
// (DiffMsg). Where the tab was left, for going back to it later, is a Place.
package code

import (
	"context"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/cursor"
	"github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// OpenMsg asks the screen to open the file of Entry, listed at the revision
// shown.
type OpenMsg struct {
	Entry git.TreeEntry
	Rev   string // the revision Entry is listed at
}

// DiffMsg asks the screen for the diff of Commit, the revision shown.
type DiffMsg struct{ Commit string }

// Place is where the tab was left: the directory, and the entry under the
// cursor ("" for none).
type Place struct {
	Dir, Entry string
}

// Styles are the tab's styles.
type Styles struct {
	Note   lipgloss.Style // dim notes, and the breadcrumb
	Cursor lipgloss.Style // the row cursor marker
	Dir    lipgloss.Style // a directory's row
	File   lipgloss.Style // a file's row
}

// loadedMsg is a listing as read.
type loadedMsg struct {
	job     uint64
	rev     string
	dir     string // the directory listed
	entries []git.TreeEntry
	err     error
	missing string // the directory asked for, when it was not found and dir is its nearest ancestor
}

// Model is the Code tab. Its zero value is not usable; build it with New.
type Model struct {
	ctx    context.Context
	styles Styles

	width, height int

	git browse.Reader
	rev string // the revision asked for ("" = none)
	dir string // the directory asked for
	// selected is the entry to put the cursor on once the listing for dir
	// is shown.
	selected string
	job      job.Job // the listing in flight
	loading  string  // key(rev, dir) it is for

	// The listing shown, and what it is for (key(rev, dir), "" = none).
	key     string
	entries []git.TreeEntry
	err     error
	cursor  int
	scroll  int
	missing string // the path the revision lacks, noted until ClearNote
}

// key identifies a listing by revision and directory.
func key(rev, dir string) string { return rev + "\x00" + dir }

// New builds the tab at the root, whose loads run in ctx.
func New(ctx context.Context, st Styles) Model {
	return Model{
		ctx:    ctx,
		styles: st,
		width:  1,
		height: 1,
	}
}

// SetSize sets the width and height of the tab's content area.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.follow()
	return m
}

// Load lists the directory shown at rev, read through r, unless it is
// listed or listing already.
func (m Model) Load(r browse.Reader, rev string) (Model, tea.Cmd) {
	if rev == "" {
		return m, nil
	}
	m.git, m.rev = r, rev
	if m.shown() {
		m.applySelected()
		return m, nil
	}
	if m.job.Running() && m.loading == key(rev, m.dir) {
		return m, nil
	}
	cmd := m.load()
	return m, cmd
}

// Reset forgets the revision asked for, for the screen to pin another: the
// listing shown is no longer the one wanted, so a selection asked for after
// it waits for the next revision's listing, and the listing in flight is
// dropped. The directory is kept.
func (m Model) Reset() Model {
	m.job.Stop()
	m.rev, m.loading = "", ""
	return m
}

// Show shows dir with the cursor on the entry at selected: at once when dir
// is listed already, else once Load lists it.
func (m Model) Show(dir, selected string) Model {
	m.dir, m.selected = dir, selected
	if m.shown() {
		m.applySelected()
	}
	return m
}

// ShowMissing shows dir in place of missing, a path below it the revision
// does not have, with a note saying so and the cursor on the way to it.
func (m Model) ShowMissing(dir, missing string) Model {
	m = m.Show(dir, childOn(dir, missing))
	m.missing = missing
	return m
}

// ClearNote drops the note on a missing path.
func (m Model) ClearNote() Model {
	m.missing = ""
	return m
}

// Resume shows the directory where it was left (see Place).
func (m Model) Resume(p Place) Model {
	return m.Show(p.Dir, p.Entry)
}

// Place is where the tab is, to Resume it later.
func (m Model) Place() Place {
	p := Place{Dir: m.dir}
	if e, ok := m.Selected(); ok {
		p.Entry = e.Path
	}
	return p
}

// Dir is the directory shown ("" for the root).
func (m Model) Dir() string { return m.dir }

// Selected is the entry under the cursor, if the directory is listed.
func (m Model) Selected() (git.TreeEntry, bool) {
	if !m.shown() || m.cursor >= len(m.entries) {
		return git.TreeEntry{}, false
	}
	return m.entries[m.cursor], true
}

// shown reports whether the listing shown is for the directory and revision
// asked for.
func (m Model) shown() bool {
	return m.rev != "" && m.key == key(m.rev, m.dir)
}

// load lists the directory asked for. A directory the revision does not
// have is replaced by its nearest ancestor that it does.
func (m *Model) load() tea.Cmd {
	m.job.Stop()
	var ctx context.Context
	m.job, ctx = job.Start(m.ctx)
	m.loading = key(m.rev, m.dir)
	r, rev, dir, id := m.git, m.rev, m.dir, m.job.ID()
	return func() tea.Msg {
		msg := loadedMsg{
			job: id,
			rev: rev,
		}
		msg.dir, msg.entries, msg.err = browse.NearestDir(ctx, r, rev, dir)
		if msg.dir != dir {
			msg.missing = dir
		}
		return msg
	}
}

// Update handles the tab's keys and the replies to its loads.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if !m.job.Is(msg.job) {
			return m, nil
		}
		m.job.Stop()
		m.loading = ""
		m.apply(msg)
	case tea.KeyPressMsg:
		return m.press(msg)
	}
	return m, nil
}

// apply shows a listing, with the cursor on the entry asked for or at the
// top. A listing of an ancestor in place of a missing directory moves the
// tab there.
func (m *Model) apply(msg loadedMsg) {
	m.entries, m.err = msg.entries, msg.err
	if msg.missing != "" {
		m.dir, m.missing = msg.dir, msg.missing
		m.selected = childOn(msg.dir, msg.missing)
	}
	m.key = key(msg.rev, msg.dir)
	m.cursor, m.scroll = 0, 0
	m.applySelected()
}

// applySelected puts the cursor on the entry asked for, if it is listed, and
// forgets it. The listing shown is the one wanted, so a listing in flight is
// dropped.
func (m *Model) applySelected() {
	m.job.Stop()
	m.loading = ""
	if i := slices.IndexFunc(m.entries, func(e git.TreeEntry) bool { return e.Path == m.selected }); i >= 0 {
		m.cursor = i
	}
	m.selected = ""
	m.follow()
}

// childOn is the entry directly under dir on the way to p, so the cursor
// lands on the part of a missing path that still exists.
func childOn(dir, p string) string {
	rest := p
	if dir != "" {
		rest = strings.TrimPrefix(p, dir+"/")
	}
	first, _, _ := strings.Cut(rest, "/")
	if dir == "" {
		return first
	}
	return dir + "/" + first
}

// press moves the cursor, enters a directory or asks to open a file (enter,
// space, right, l), leaves the directory with the cursor on it (backspace,
// left, h, -), and asks for the revision's diff (d).
func (m Model) press(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.rev == "" {
		return m, nil
	}
	switch msg.String() {
	case "enter", "space", "right", "l":
		e, ok := m.Selected()
		switch {
		case !ok:
		case e.Kind == git.EntryDir:
			m.dir, m.selected = e.Path, ""
			cmd := m.load()
			return m, cmd
		default:
			rev := m.rev
			return m, func() tea.Msg {
				return OpenMsg{
					Entry: e,
					Rev:   rev,
				}
			}
		}
	case "d":
		rev := m.rev
		return m, func() tea.Msg { return DiffMsg{Commit: rev} }
	case "backspace", "left", "h", "-":
		if m.dir != "" {
			m.selected, m.dir = m.dir, browse.ParentDir(m.dir)
			if m.shown() {
				m.applySelected()
				return m, nil
			}
			cmd := m.load()
			return m, cmd
		}
	default:
		m.cursor, _ = cursor.Move(msg.String(), m.cursor, len(m.entries), m.listHeight())
	}
	m.follow()
	return m, nil
}

// follow scrolls the list as little as it takes to keep the cursor in view.
func (m *Model) follow() {
	if m.shown() && m.err == nil && len(m.entries) > 0 {
		m.scroll = cursor.Follow(m.scroll, m.cursor, m.cursor, len(m.entries), m.listHeight())
	}
}

// listHeight is how many rows fit under the breadcrumb.
func (m Model) listHeight() int {
	return max(m.height-1, 1)
}

// View renders the tab, exactly as tall as the height set: the breadcrumb
// and the listing, windowed to keep the cursor in view.
func (m Model) View() string {
	switch {
	case !m.shown():
		return text.Fit(m.styles.Note.Render("Loading…"), m.height)
	case m.err != nil:
		return text.Fit(m.styles.Note.Render("Failed to load tree:\n"+m.err.Error()), m.height)
	}
	crumb := m.styles.Note.Render("/" + m.dir)
	if m.missing != "" {
		crumb += m.styles.Note.Render("  · " + m.missingNote())
	}
	h := m.listHeight()
	if len(m.entries) == 0 {
		return crumb + "\n" + text.Fit(m.styles.Note.Render("(empty)"), h)
	}
	// Only the rows in view are rendered.
	start := max(min(m.scroll, len(m.entries)), 0)
	end := min(start+h, len(m.entries))
	rows := make([]string, 0, h)
	for i := start; i < end; i++ {
		rows = append(rows, m.row(m.entries[i], i == m.cursor))
	}
	return crumb + "\n" + strings.Join(text.Window(rows, 0, h), "\n")
}

// missingNote says which path the revision lacks, relative to the directory
// shown in its place.
func (m Model) missingNote() string {
	rel := m.missing
	if m.dir != "" {
		rel = strings.TrimPrefix(rel, m.dir+"/")
	}
	return rel + " not found at " + git.ShortHash(m.rev)
}

// row renders one entry: a cursor marker and the name, with directories
// styled and suffixed with "/".
func (m Model) row(e git.TreeEntry, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.Cursor.Render("> ")
	}
	label := e.Name
	style := m.styles.File
	if e.Kind == git.EntryDir {
		label += "/"
		style = m.styles.Dir
	}
	return marker + style.Render(widget.Truncate(label, m.width-2))
}

// Hints are the tab's key hints.
func (m Model) Hints() []keyhint.Binding {
	return []keyhint.Binding{keyhint.Bind("d", "diff").Dropped(1)}
}
