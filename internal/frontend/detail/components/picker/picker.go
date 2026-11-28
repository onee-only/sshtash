// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package picker is the detail screen's ref picker: a dropdown of the
// repository's branches and tags, with a box to type a commit hash into. It
// reports what was picked with a PickedMsg; what picking means (moving to the
// revision, or comparing against it) is the screen's to decide.
package picker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// PickedMsg is the ref the user picked: a branch or a tag, or the commit a
// typed hash named. The picker has closed.
type PickedMsg struct{ Ref git.Ref }

// Resolver expands a commit hash prefix to its commit; see
// git.Repository.ResolveCommit.
type Resolver func(ctx context.Context, prefix string) (*git.Commit, error)

// Styles are the picker's styles.
type Styles struct {
	Box        lipgloss.Style // a box's border: the ref list's, the hash box's
	BoxBlurred lipgloss.Style // the ref list's border while the hash box has focus
	Header     lipgloss.Style // the title and the "Branches"/"Tags" headers
	Item       lipgloss.Style // an unselected ref
	Active     lipgloss.Style // the ref under the cursor
	Note       lipgloss.Style // loading, empty and error notes
}

// Options are what the picker is opened with.
type Options struct {
	Branches, Tags []git.Ref
	// Loaded is false while the refs are still being listed; Err is the
	// listing's error, if any (refs listed before it are shown).
	Loaded bool
	Err    error
	// Seed is the full name of the ref the cursor starts on, if listed.
	Seed string
	// Title, if any, is shown above the refs.
	Title string
	// Resolve looks up a typed commit hash.
	Resolve Resolver
}

// Model is the picker. Its zero value is not usable; build it with New. It
// starts closed.
type Model struct {
	ctx    context.Context
	styles Styles
	height int // the lines the picker may take, borders included
	width  int // and the columns, 0 for as many as it needs

	open    bool
	title   string
	seed    string
	loaded  bool
	err     error
	resolve Resolver

	refs   []git.Ref // branches first, then tags: the rows the cursor walks
	cursor int
	scroll int // the first row shown

	// The commit hash box (":"): whether it has focus, the lookup running
	// (lookup is its request number, 0 for none) and the last one's error.
	typing    bool
	input     textinput.Model
	lookup    uint64 // see lookups
	hashErr   error
	resolving bool // a lookup is running
}

// resolvedMsg is a hash lookup's reply.
type resolvedMsg struct {
	id     uint64
	commit *git.Commit
	err    error
}

// lookups numbers the lookups, process-wide, so a reply meant for another
// copy of the picker (another repository's screen) never matches.
var lookups atomic.Uint64

// New builds a closed picker whose lookups run in ctx.
func New(ctx context.Context, st Styles) Model {
	in := textinput.New()
	in.Prompt = ""
	in.Placeholder = "commit hash"
	in.CharLimit = 40
	in.SetWidth(42)
	// A cursor that does not blink needs no timer messages.
	is := in.Styles()
	is.Cursor.Blink = false
	in.SetStyles(is)
	return Model{ctx: ctx, styles: st, input: in}
}

// Open opens the picker on o's refs, the cursor on its seed.
func (m Model) Open(o Options) Model {
	m = m.stopTyping()
	m.open, m.title, m.seed, m.resolve = true, o.Title, o.Seed, o.Resolve
	m.scroll = 0
	return m.SetRefs(o.Branches, o.Tags, o.Loaded, o.Err)
}

// SetRefs replaces the refs listed, as when their listing arrives, moving the
// cursor back to the seed.
func (m Model) SetRefs(branches, tags []git.Ref, loaded bool, err error) Model {
	m.refs = append(append(make([]git.Ref, 0, len(branches)+len(tags)), branches...), tags...)
	m.loaded, m.err = loaded, err
	m.cursor = 0
	for i, r := range m.refs {
		if r.Full == m.seed {
			m.cursor = i
			break
		}
	}
	return m.follow()
}

// Close closes the picker, abandoning any hash being typed or looked up.
func (m Model) Close() Model {
	m.open = false
	return m.stopTyping()
}

// IsOpen reports whether the picker is open.
func (m Model) IsOpen() bool { return m.open }

// Typing reports whether the hash box has focus: every key edits it.
func (m Model) Typing() bool { return m.open && m.typing }

// Selected is the ref under the cursor, if any.
func (m Model) Selected() (git.Ref, bool) {
	if !m.open || m.cursor >= len(m.refs) {
		return git.Ref{}, false
	}
	return m.refs[m.cursor], true
}

// SetHeight sets the lines the picker may take.
func (m Model) SetHeight(h int) Model {
	m.height = h
	return m.follow()
}

// SetWidth sets how many columns the picker may take: a ref's name too long
// for them is cut, so the commit box beside the list stays on screen.
func (m Model) SetWidth(w int) Model {
	m.width = max(w, 0)
	return m
}

// Update handles keys and pastes while the picker is open, and the replies
// to its lookups.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case resolvedMsg:
		if msg.id != m.lookup || !m.open {
			return m, nil
		}
		m.lookup, m.resolving = 0, false
		if msg.err != nil {
			m.hashErr = msg.err
			return m, nil
		}
		return m.pick(git.CommitRef(msg.commit.Hash))
	case tea.PasteMsg:
		if m.Typing() {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		if !m.open {
			return m, nil
		}
		if m.typing {
			return m.typingKey(msg)
		}
		return m.listKey(msg)
	}
	return m, nil
}

// listKey handles keys on the ref list.
func (m Model) listKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q", "b":
		return m.Close(), nil
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = max(min(m.cursor+1, len(m.refs)-1), 0)
	case ":":
		m.typing, m.hashErr = true, nil
		m.input.SetValue("")
		return m, m.input.Focus()
	case "enter", "space":
		if ref, ok := m.Selected(); ok {
			return m.pick(ref)
		}
		return m.Close(), nil
	}
	return m.follow(), nil
}

// typingKey handles keys while a commit hash is typed: enter looks it up,
// esc returns to the ref list, and everything else edits the input.
func (m Model) typingKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		return m.stopTyping(), nil
	case "enter":
		if m.resolving || m.resolve == nil {
			return m, nil
		}
		m.lookup, m.resolving, m.hashErr = lookups.Add(1), true, nil
		ctx, resolve, id := m.ctx, m.resolve, m.lookup
		prefix := strings.TrimSpace(m.input.Value())
		return m, func() tea.Msg {
			c, err := resolve(ctx, prefix)
			return resolvedMsg{id: id, commit: c, err: err}
		}
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// pick closes the picker and reports ref picked.
func (m Model) pick(ref git.Ref) (Model, tea.Cmd) {
	return m.Close(), func() tea.Msg { return PickedMsg{Ref: ref} }
}

// stopTyping closes the hash box. A lookup still running is dropped when it
// arrives.
func (m Model) stopTyping() Model {
	m.typing, m.resolving, m.hashErr, m.lookup = false, false, nil, 0
	m.input.Blur()
	return m
}

// follow scrolls the list as little as needed to show the cursor.
func (m Model) follow() Model {
	rows, cursor := m.rows()
	m.scroll = widget.Follow(m.scroll, cursor, cursor, len(rows), m.listHeight())
	return m
}

// listHeight is how many rows of refs fit inside the list's border: less
// the title and a blank line, and the note that some refs failed to load.
func (m Model) listHeight() int {
	h := m.height - 2
	if m.title != "" {
		h -= 2
	}
	if m.err != nil && len(m.refs) > 0 {
		h--
	}
	return max(h, 1)
}

// Hints are the key hints while the picker is open.
func (m Model) Hints() []keyhint.Binding {
	if m.typing {
		return []keyhint.Binding{keyhint.Bind("enter", "go"), keyhint.Bind("esc", "cancel")}
	}
	return []keyhint.Binding{keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "select"), keyhint.Bind(":", "commit").Dropped(1), keyhint.Bind("esc/q", "cancel")}
}

// View renders the ref list, windowed to the picker's height, with the
// commit hash box beside it while it is open. The box being typed into has
// the highlighted border.
func (m Model) View() string {
	refs := m.styles.Box
	if m.typing {
		refs = m.styles.BoxBlurred
	}
	var box string
	room := m.width // for the list, its border included
	if m.typing {
		box = m.styles.Box.Render(strings.Join(m.hashLines(), "\n"))
		room -= lipgloss.Width(box) + 1
	}
	names := 0 // no limit
	if m.width > 0 {
		names = max(room-refs.GetHorizontalFrameSize()-2, minNameWidth) // less "> "
	}
	list := refs.Render(strings.Join(m.listLines(names), "\n"))
	if !m.typing {
		return list
	}
	return lipgloss.JoinHorizontal(lipgloss.Top, list, " ", box)
}

// minNameWidth is the least of a ref's name the list shows.
const minNameWidth = 8

// row is one line of the list: a group header, the blank line between
// groups, or the ref at index ref.
type row struct {
	header string // the group label, for a header row
	ref    int    // index into refs, or -1 for a header or blank row
}

// rows lays the list out and returns the row of the cursor. Group headers
// ("Branches"/"Tags") come before the first ref of each kind, with a blank
// line between groups, so the two namespaces stay visually separate even
// though the cursor treats the list as flat.
func (m Model) rows() (rows []row, cursorRow int) {
	prevKind := git.RefKind(-1)
	for i, r := range m.refs {
		if r.Kind != prevKind {
			if i > 0 {
				rows = append(rows, row{ref: -1})
			}
			rows = append(rows, row{header: groupLabel(r.Kind), ref: -1})
			prevKind = r.Kind
		}
		if i == m.cursor {
			cursorRow = len(rows)
		}
		rows = append(rows, row{ref: i})
	}
	return rows, cursorRow
}

// listLines is the ref list (or its loading, empty or error note) inside its
// border, the names cut to names cells (0 for no limit).
func (m Model) listLines(names int) []string {
	var body []string
	if m.title != "" {
		body = append(body, m.styles.Header.Render(m.title), "")
	}
	switch {
	case !m.loaded:
		body = append(body, m.styles.Note.Render("loading branches and tags…"))
	case len(m.refs) == 0 && m.err != nil:
		body = append(body, m.styles.Note.Render("Failed to list refs:\n"+m.err.Error()))
	case len(m.refs) == 0:
		body = append(body, m.styles.Note.Render("no branches or tags"))
	default:
		rows, _ := m.rows()
		height := min(m.listHeight(), len(rows))
		start := max(min(m.scroll, len(rows)-height), 0)
		for _, r := range rows[start : start+height] {
			body = append(body, m.renderRow(r, names))
		}
		if m.err != nil {
			body = append(body, m.styles.Note.Render("(some refs failed to load)"))
		}
	}
	return body
}

// renderRow renders one row of the list, its name cut to names cells (0
// for no limit).
func (m Model) renderRow(r row, names int) string {
	if r.header != "" {
		return m.styles.Header.Render(r.header)
	}
	if r.ref < 0 {
		return ""
	}
	name := m.refs[r.ref].Name
	if names > 0 {
		name = widget.Truncate(name, names)
	}
	if r.ref == m.cursor {
		return m.styles.Active.Render("> " + name)
	}
	return m.styles.Item.Render("  " + name)
}

// hashLines is the commit hash box: its title, the input below it, and the
// lookup's status or error when there is one.
func (m Model) hashLines() []string {
	lines := []string{m.styles.Header.Render("Commit"), m.input.View()}
	switch {
	case m.resolving:
		lines = append(lines, m.styles.Note.Render("resolving…"))
	case m.hashErr != nil:
		lines = append(lines, m.styles.Note.Render(hashErrText(m.hashErr)))
	}
	return lines
}

// hashErrText explains why a typed commit hash was not accepted.
func hashErrText(err error) string {
	switch {
	case errors.Is(err, git.ErrBadPrefix):
		return fmt.Sprintf("not a commit hash (%d–40 hex digits)", git.MinPrefixLen)
	case errors.Is(err, git.ErrAmbiguous):
		return "ambiguous; type more digits"
	case errors.Is(err, git.ErrResolve):
		return "no commit matches"
	}
	return "lookup failed: " + err.Error()
}

// groupLabel is the header shown above a kind's refs.
func groupLabel(kind git.RefKind) string {
	if kind == git.RefTag {
		return "Tags"
	}
	return "Branches"
}
