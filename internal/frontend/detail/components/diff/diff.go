// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package diff is the detail screen's diff view: what a commit changed,
// compared with its first parent or against another ref.
//
// It opens over whatever was shown and takes the content area: first a list
// of the changed files, git status style, then one file's diff at a time,
// with n/N for the next and previous file. esc (or q) goes back a step: from
// a file to the list, from a comparison's list to the commit's own diff, and
// from that it closes. The commit is the diff's own, not the screen's pinned
// revision, which it leaves as it is.
//
// b asks the screen (CompareMsg) for a ref to compare the commit against
// instead of its parent, which the screen gives with CompareWith: by default
// from where the two histories meet, as git diff base...commit does, so only
// what the commit's history brought is shown; . toggles to comparing the two
// trees directly (base..commit).
//
// The list comes first, from the trees alone. Then the files are diffed one
// at a time in the background (Work), the open one first, which fills in
// each row's +/- counts; a file opened later is shown at once. Only one job
// runs at a time, and closing the diff cancels it, though a file whose line
// diff has started is diffed to the end (see git.FileDiff).
package diff

import (
	"context"
	"slices"
	"sync/atomic"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/pane"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// Reader is the part of a repository the diff reads; *git.Repository
// satisfies it.
type Reader interface {
	Compare(ctx context.Context, base, head string, mergeBase bool) (git.Comparison, error)
	FileDiff(ctx context.Context, c git.Change, maxSize int64) (git.FileDiff, error)
}

// CompareMsg asks the screen for a ref to compare the diff's commit against
// (see CompareWith).
type CompareMsg struct{}

// NoticeMsg is a note for the screen to show on the diff's bar (see Bar)
// until the next key.
type NoticeMsg struct{ Text string }

// Styles are the diff's styles.
type Styles struct {
	Note       lipgloss.Style // dim notes and labels
	Subject    lipgloss.Style // a ref's name
	Hash       lipgloss.Style // a short commit hash, and a modified file's letter
	Rule       lipgloss.Style // the rule under the bar
	Path       lipgloss.Style // the open file's path
	File       lipgloss.Style // a path in the list
	Renamed    lipgloss.Style // a renamed file's letter
	Cursor     lipgloss.Style // the list's cursor marker
	Add        lipgloss.Style // an added line, and the count of them
	Delete     lipgloss.Style // a deleted line, and the count of them
	Hunk       lipgloss.Style // a hunk's "@@" header
	LineNumber lipgloss.Style // the gutter
}

// Model is the diff view. Its zero value is not usable; build it with New. It
// starts closed.
type Model struct {
	ctx    context.Context
	styles Styles
	// The escape sequences that open Add, Delete and Hunk, for painting
	// many lines cheaply.
	addOpen, delOpen, hunkOpen string

	width, height int
	vp            viewport.Model

	git    Reader
	commit string // "" while closed
	tipOf  string // the ref the commit is the tip of, if any, to name it by
	// title, if set, is what the diff is of, in place of a commit and what
	// it is compared with: a diff opened with OpenFixed, of files that are
	// no commit's, compared with nothing else.
	title string

	// base is the ref the commit is compared against; Full "" compares it
	// with its first parent. twoDot compares the trees directly rather
	// than from the merge base, and own is the cursor in the commit's own
	// diff, restored when the comparison is closed.
	base   git.Ref
	twoDot bool
	own    int

	listed  bool // the changes have arrived (cmp or err)
	cmp     git.Comparison
	changes []git.Change // cmp.Changes
	files   []result     // per change, its diff once computed
	err     error

	cursor, scroll int
	open           bool   // the file under the cursor is shown, not the list
	focus          string // a path to put the cursor on once the list arrives
	focusOpen      bool   // and to open
	wrap           bool   // soft-wrap long lines instead of scrolling sideways

	// The background job: its cancel (nil for none) and request number
	// (job, 0 for none; see jobs).
	stop context.CancelFunc
	job  uint64

	// The open file's lines as laid out: the gutter's line numbers before
	// and after for each (0 = none), and the change they are for (-1 =
	// none).
	oldNo, newNo []int
	shown        int
}

// result is one change's diff, once computed. A diff far off screen keeps
// only its counts (trimmed): what it holds of the file's lines is let go,
// and diffed again, from the repository's cache likely, should the file be
// opened.
type result struct {
	done    bool
	trimmed bool
	diff    git.FileDiff
	err     error
}

// listedMsg carries the files the diff changed.
type listedMsg struct {
	job uint64
	cmp git.Comparison
	err error
}

// diffedMsg carries the diff of the change at index.
type diffedMsg struct {
	job   uint64
	index int
	diff  git.FileDiff
	err   error
}

// jobs numbers the jobs, process-wide, so a reply meant for another copy of
// the view (another repository's screen) never matches.
var jobs atomic.Uint64

// New builds a closed diff view whose jobs run in ctx.
func New(ctx context.Context, st Styles) Model {
	return Model{
		ctx: ctx, styles: st, vp: viewport.New(),
		addOpen: text.SGROpen(st.Add), delOpen: text.SGROpen(st.Delete), hunkOpen: text.SGROpen(st.Hunk),
	}
}

// Open shows the diff of commit read through r, opening the file at focus
// (if it is among the changes) once the list arrives. tipOf names the
// commit when it is that ref's tip.
func (m Model) Open(r Reader, commit, focus, tipOf string) (Model, tea.Cmd) {
	m.git, m.tipOf = r, tipOf
	return m.show(Model{commit: commit, focus: focus, focusOpen: focus != ""})
}

// OpenFixed shows the diff r lists for no commit (Compare is asked with
// head "fixed"), as title says it is: a diff of what is not a commit, which
// is compared with nothing else, b and . doing nothing, and closes from its
// list.
func (m Model) OpenFixed(r Reader, title string) (Model, tea.Cmd) {
	m.git, m.tipOf = r, ""
	m, cmd := m.show(Model{commit: "fixed"})
	m.title = title
	return m, cmd
}

// CompareWith compares the commit against base, keeping the cursor (or the
// open file) on the same path if the comparison has it.
func (m Model) CompareWith(base git.Ref) (Model, tea.Cmd) {
	if m.commit == "" || m.title != "" {
		return m, nil
	}
	next := Model{commit: m.commit, base: base, twoDot: m.twoDot, own: m.own, wrap: m.wrap}
	if m.base.Full == "" {
		next.own = m.cursor
	}
	if m.cursor < len(m.changes) {
		next.focus, next.focusOpen = m.changes[m.cursor].Path(), m.open
	}
	return m.show(next)
}

// show replaces the diff's state with that of d, a diff not yet listed, and
// lists its changes.
func (m Model) show(d Model) (Model, tea.Cmd) {
	m = m.Close()
	m.commit, m.base, m.twoDot, m.own, m.wrap = d.commit, d.base, d.twoDot, d.own, d.wrap
	m.cursor, m.focus, m.focusOpen = d.cursor, d.focus, d.focusOpen
	m.shown = -1

	ctx, job := m.start()
	g, commit, base, mergeBase := m.git, m.commit, m.base.Full, !m.twoDot
	return m, func() tea.Msg {
		cmp, err := g.Compare(ctx, base, commit, mergeBase)
		return listedMsg{job: job, cmp: cmp, err: err}
	}
}

// Close closes the diff, cancelling its job.
func (m Model) Close() Model {
	m = m.stopJob()
	m.commit, m.base, m.twoDot, m.own, m.title = "", git.Ref{}, false, 0, ""
	m.listed, m.cmp, m.changes, m.files, m.err = false, git.Comparison{}, nil, nil, nil
	m.cursor, m.scroll, m.open, m.focus, m.focusOpen, m.wrap = 0, 0, false, "", false, false
	m.oldNo, m.newNo, m.shown = nil, nil, -1
	return m
}

// start begins a job, cancelling the one running, and returns its context
// and number.
func (m *Model) start() (context.Context, uint64) {
	*m = m.stopJob()
	ctx, cancel := context.WithCancel(m.ctx)
	m.stop, m.job = cancel, jobs.Add(1)
	return ctx, m.job
}

// stopJob cancels the job running, if any; its reply is then dropped.
func (m Model) stopJob() Model {
	if m.stop != nil {
		m.stop()
	}
	m.stop, m.job = nil, 0
	return m
}

// IsOpen reports whether a diff is shown.
func (m Model) IsOpen() bool { return m.commit != "" }

// Commit is the commit whose diff is shown.
func (m Model) Commit() string { return m.commit }

// Base is the ref the commit is compared against, Full "" for its parent.
func (m Model) Base() git.Ref { return m.base }

// SetSize sets the content area the diff takes.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.layout(false)
	if m.listed && !m.open {
		m.scroll = widget.Follow(m.scroll, m.cursor, m.cursor, len(m.changes), m.height)
	}
	return m
}

// Update handles keys while the diff is open (esc and q included), and the
// replies to its jobs.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case listedMsg:
		if msg.job != m.job || m.job == 0 {
			return m, nil
		}
		return m.applyList(msg)
	case diffedMsg:
		if msg.job != m.job || m.job == 0 {
			return m, nil
		}
		m.applyFile(msg)
		return m, nil
	case tea.KeyPressMsg:
		if m.commit == "" {
			return m, nil
		}
		m, cmd := m.key(msg)
		if m.listed && !m.open {
			m.scroll = widget.Follow(m.scroll, m.cursor, m.cursor, len(m.changes), m.height)
		}
		return m, cmd
	}
	return m, nil
}

// applyList shows the list of changes, opening the focused file.
func (m Model) applyList(msg listedMsg) (Model, tea.Cmd) {
	m = m.stopJob() // done; releases the context
	m.listed, m.cmp, m.changes, m.err = true, msg.cmp, msg.cmp.Changes, msg.err
	m.files = make([]result, len(m.changes))
	m.cursor = max(min(m.cursor, len(m.changes)-1), 0)
	m.scroll = widget.Follow(m.scroll, m.cursor, m.cursor, len(m.changes), m.height)
	if m.focus == "" {
		return m, nil
	}
	focus, open := m.focus, m.focusOpen
	m.focus, m.focusOpen = "", false
	if i := slices.IndexFunc(m.changes, func(c git.Change) bool { return c.To == focus || c.From == focus }); i >= 0 {
		m.cursor, m.open = i, open
		m.layout(true)
		return m, nil
	}
	if msg.err == nil && open {
		return m, func() tea.Msg { return NoticeMsg{Text: focus + " is not changed here."} }
	}
	return m, nil
}

// Work starts diffing the next file in the background, if there is one and
// nothing else is running: the open file, else the first on screen not yet
// diffed. Files off screen are diffed once scrolled to: a comparison may
// change every file there is.
func (m Model) Work() (Model, tea.Cmd) {
	i := m.want()
	if i < 0 || m.stop != nil {
		return m, nil
	}
	ctx, job := m.start()
	g, c := m.git, m.changes[i]
	return m, func() tea.Msg {
		d, err := g.FileDiff(ctx, c, browse.MaxBlobSize)
		return diffedMsg{job: job, index: i, diff: d, err: err}
	}
}

// want is the change to diff next, or -1 when there is none.
func (m Model) want() int {
	if m.commit == "" || !m.listed {
		return -1
	}
	if m.open && m.cursor < len(m.files) && (!m.files[m.cursor].done || m.files[m.cursor].trimmed) {
		return m.cursor
	}
	start, end := m.onScreen()
	if i := slices.IndexFunc(m.files[start:end], func(f result) bool { return !f.done }); i >= 0 {
		return start + i
	}
	return -1
}

// onScreen is the files the list shows, [start, end).
func (m Model) onScreen() (start, end int) {
	start = max(min(m.scroll, len(m.files)), 0)
	return start, min(start+m.height, len(m.files))
}

// trim lets go of the lines of the diffs far off screen, keeping those a
// screen above and below it, and the cursor's.
func (m *Model) trim() {
	start, end := m.onScreen()
	for i := range m.files {
		f := &m.files[i]
		if i == m.cursor || (i >= start-m.height && i < end+m.height) || f.diff.Hunks == nil {
			continue
		}
		f.diff.Hunks, f.trimmed = nil, true
	}
}

// applyFile stores a file's diff, showing it if it is the open file.
func (m *Model) applyFile(msg diffedMsg) {
	*m = m.stopJob() // done; releases the context
	if msg.index >= len(m.files) {
		return
	}
	// The slice is shared with older copies of the Model; they are not
	// used again.
	m.files[msg.index] = result{done: true, diff: msg.diff, err: msg.err}
	m.trim()
	if m.open && m.cursor == msg.index {
		m.layout(true)
	}
}

// key handles a key while the diff is open.
func (m Model) key(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q":
		return m.back()
	case "b":
		if m.title != "" {
			return m, nil
		}
		return m, func() tea.Msg { return CompareMsg{} }
	case ".":
		if !m.dotsMatter() {
			return m, nil
		}
		m.twoDot = !m.twoDot
		return m.CompareWith(m.base)
	}
	if m.open {
		if pane.ScrollKey(&m.vp, msg.String()) {
			return m, nil
		}
		switch msg.String() {
		case "n":
			m.moveFile(1)
		case "N":
			m.moveFile(-1)
		case "w":
			m.wrap = !m.wrap
			m.layout(true)
		}
		return m, nil
	}
	if !m.listed || len(m.changes) == 0 {
		return m, nil
	}
	page := m.height
	switch msg.String() {
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = min(m.cursor+1, len(m.changes)-1)
	case "pgup":
		m.cursor = max(m.cursor-page, 0)
	case "pgdown":
		m.cursor = min(m.cursor+page, len(m.changes)-1)
	case "g", "home":
		m.cursor = 0
	case "G", "end":
		m.cursor = len(m.changes) - 1
	case "enter", "space", "right", "l":
		m.open = true
		m.layout(true)
	}
	return m, nil
}

// back is esc (or q): from a file back to the list, from a comparison's list
// back to the commit's own diff, and from that it closes.
func (m Model) back() (Model, tea.Cmd) {
	switch {
	case m.open:
		m.open = false
		return m, nil
	case m.base.Full != "":
		return m.show(Model{commit: m.commit, cursor: m.own, wrap: m.wrap})
	}
	return m.Close(), nil
}

// dotsMatter reports whether the diff is a comparison whose two ways (from
// the merge base, or directly) differ: not when the base is an ancestor of
// the commit, nor when they share no history.
func (m Model) dotsMatter() bool {
	return m.base.Full != "" && m.listed && m.err == nil && !m.cmp.Linear && !m.cmp.Unrelated
}

// moveFile shows the file delta away from the open one, if there is one.
func (m *Model) moveFile(delta int) {
	if i := m.cursor + delta; i >= 0 && i < len(m.changes) {
		m.cursor = i
		m.layout(true)
	}
}

// layout sizes the viewport to the content area and, with reset, fills it
// with the open file's diff.
func (m *Model) layout(reset bool) {
	vp := &m.vp
	vp.SetWidth(m.width)
	vp.SetHeight(m.height)
	if !reset || !m.open || m.cursor >= len(m.changes) {
		return
	}
	f := m.files[m.cursor]
	if m.shown != m.cursor { // another file starts at its top
		vp.GotoTop()
	}
	m.shown = m.cursor
	y := vp.YOffset()

	vp.LeftGutterFunc = viewport.NoGutter
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.SetXOffset(0)
	m.oldNo, m.newNo = nil, nil
	if note := fileNote(m.changes[m.cursor], f); note != "" {
		vp.SetContent(m.styles.Note.Render(note))
		return
	}

	lines := m.lines(f.diff)
	vp.LeftGutterFunc = m.gutter()
	if !m.wrap {
		vp.SetHorizontalStep(pane.HorizontalStep)
		if pad := pane.SidePad(vp, false); pad != "" {
			lines[text.Widest(lines)] += pad
		}
	}
	pane.SetLines(vp, lines, m.wrap)
	vp.SetYOffset(y)
}
