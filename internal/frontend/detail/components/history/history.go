// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package history is the detail screen's History tab: the pinned revision's
// commit log, one page at a time, with the commit under the cursor expanded
// to its whole message.
//
// Pages are read off the UI goroutine through the revision's pager, which
// keeps one walk open across pages (see browse.Pager); a reply is kept only if
// it is for the page asked for last.
//
// The tab talks to the screen through messages: enter (or space) on a commit
// asks the screen to move to it (OpenMsg), and d asks for its diff
// (DiffMsg). Where the tab was left, for going back to it later, is a Place.
package history

import (
	"context"
	"strconv"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// PageSize is how many commits a page holds unless WithPageSize says
// otherwise.
const PageSize = 50

// OpenMsg asks the screen to move to Commit, a commit other than the one
// shown.
type OpenMsg struct{ Commit string }

// DiffMsg asks the screen for the diff of Commit.
type DiffMsg struct{ Commit string }

// Place is where the tab was left: the page, and the commit under the
// cursor ("" for none).
type Place struct {
	Page   int
	Commit string
}

// Styles are the tab's styles.
type Styles struct {
	Note    lipgloss.Style // dim notes (loading, errors, no commits)
	Cursor  lipgloss.Style // the row cursor marker
	Hash    lipgloss.Style // a commit's short hash
	Subject lipgloss.Style // its subject
	Date    lipgloss.Style // its date, at the right edge
	Body    lipgloss.Style // the expanded message body
	More    lipgloss.Style // the "…" after a collapsed commit that has a body
	Page    widget.PageStyles
}

// jobs numbers the page loads, process-wide, so a reply meant for another
// copy of the tab, or another tab, never matches.
var jobs atomic.Uint64

// loadedMsg is a page as read.
type loadedMsg struct {
	job     uint64
	rev     string
	page    int
	commits []git.Commit
	hasNext bool
	err     error
}

// Model is the History tab. Its zero value is not usable; build it with New.
type Model struct {
	ctx      context.Context
	styles   Styles
	pageSize int

	width, height int

	git   browse.Reader
	rev   string // the revision asked for ("" = none)
	pager *browse.Pager
	job   uint64             // the load in flight (0 = none)
	stop  context.CancelFunc // stops it; nil with none
	// restore is where to put the tab once the next page loads: a page to
	// load, and a commit to put the cursor on.
	restore Place

	// The page shown, for the revision loaded ("" = none yet).
	loaded  string
	err     error
	commits []git.Commit
	page    int
	hasNext bool
	cursor  int
	scroll  int

	// bodies keeps the last body laid out: it is asked for on every key and
	// every frame, and wrapping a long one each time would cost each.
	bodies *bodyCache
}

// bodyCache is a commit's body as laid out at a width.
type bodyCache struct {
	hash  string
	width int
	lines []string
}

// maxBody is how much of a commit's body is shown: the rest is cut, and
// said to be.
const maxBody = 16 << 10

// New builds the tab, whose loads run in ctx.
func New(ctx context.Context, st Styles) Model {
	return Model{ctx: ctx, styles: st, pageSize: PageSize, width: 1, height: 1, bodies: new(bodyCache)}
}

// WithPageSize sets how many commits a page holds.
func (m Model) WithPageSize(n int) Model {
	m.pageSize = max(n, 1)
	return m
}

// SetSize sets the width and height of the tab's content area.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.follow()
	return m
}

// Load shows rev's history, read through r, loading its first page (or the
// page Resume asked for) unless it is shown or loading already.
func (m Model) Load(r browse.Reader, rev string) (Model, tea.Cmd) {
	if rev == "" {
		return m, nil
	}
	if m.loaded == rev || (m.rev == rev && m.job != 0) {
		m.rev = rev
		return m, nil
	}
	m.git, m.rev = r, rev
	return m, m.loadPage(m.restore.Page)
}

// Reset forgets the revision asked for, for the screen to pin another: the
// load in flight is dropped, and so is the place Resume asked for.
func (m Model) Reset() Model {
	m = m.Close()
	m.rev, m.restore = "", Place{}
	return m
}

// Resume has the next revision loaded open where it was left (see Place).
func (m Model) Resume(p Place) Model {
	m.restore = p
	return m
}

// Place is where the tab is, to Resume it later; the zero Place while the
// revision asked for is not shown.
func (m Model) Place() Place {
	if !m.shown() || m.cursor >= len(m.commits) {
		return Place{}
	}
	return Place{Page: m.page, Commit: m.commits[m.cursor].Hash}
}

// Close stops reading the history: the load in flight, if any, and its
// walk.
func (m Model) Close() Model {
	m.stopLoad()
	if m.pager != nil {
		m.pager.Close()
		m.pager = nil
	}
	return m
}

// stopLoad stops the load in flight, if any: its reply is not shown.
func (m *Model) stopLoad() {
	if m.stop != nil {
		m.stop()
	}
	m.job, m.stop = 0, nil
}

// loadPage reads page of the history asked for, through its pager: a new
// revision gets a new pager, and the old one is closed.
func (m *Model) loadPage(page int) tea.Cmd {
	if m.pager == nil || m.pager.Rev() != m.rev {
		if m.pager != nil {
			m.pager.Close()
		}
		m.pager = browse.NewPager(m.git, m.rev)
	}
	m.stopLoad()
	var ctx context.Context
	ctx, m.stop = context.WithCancel(m.ctx)
	m.job = jobs.Add(1)
	pager, rev, size, job := m.pager, m.rev, m.pageSize, m.job
	return func() tea.Msg {
		commits, hasNext, err := pager.Page(ctx, page, size)
		return loadedMsg{job: job, rev: rev, page: page, commits: commits, hasNext: hasNext, err: err}
	}
}

// shown reports whether the page shown is for the revision asked for.
func (m Model) shown() bool {
	return m.rev != "" && m.loaded == m.rev
}

// listed reports whether a non-empty page is shown.
func (m Model) listed() bool {
	return m.shown() && m.err == nil && len(m.commits) > 0
}

// MultiPage reports whether the history spans more than one page.
func (m Model) MultiPage() bool {
	return m.page > 0 || m.hasNext
}

// Update handles the tab's keys and the replies to its loads.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if msg.job != m.job || m.job == 0 {
			return m, nil
		}
		m.stopLoad()
		m.apply(msg)
	case tea.KeyPressMsg:
		return m.press(msg)
	}
	return m, nil
}

// apply shows a loaded page, with the cursor on the commit Resume asked for
// or at the top.
func (m *Model) apply(msg loadedMsg) {
	m.loaded, m.err = msg.rev, msg.err
	m.commits, m.page, m.hasNext = msg.commits, msg.page, msg.hasNext
	m.cursor, m.scroll = 0, 0
	for i, c := range m.commits {
		if c.Hash == m.restore.Commit {
			m.cursor = i
			break
		}
	}
	m.restore = Place{}
	m.follow()
}

// press moves the cursor, pages the history forward (right / l) and back
// (left / h), and asks the screen to open (enter / space) or diff (d) the
// commit under the cursor.
func (m Model) press(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if !m.shown() {
		return m, nil
	}
	switch msg.String() {
	case "d":
		if m.cursor < len(m.commits) {
			c := m.commits[m.cursor].Hash
			return m, func() tea.Msg { return DiffMsg{Commit: c} }
		}
	case "enter", "space":
		if m.cursor < len(m.commits) && m.commits[m.cursor].Hash != m.rev {
			c := m.commits[m.cursor].Hash
			return m, func() tea.Msg { return OpenMsg{Commit: c} }
		}
	case "up", "k":
		m.cursor = max(m.cursor-1, 0)
	case "down", "j":
		m.cursor = max(min(m.cursor+1, len(m.commits)-1), 0)
	case "right", "l":
		if m.hasNext {
			return m, m.loadPage(m.page + 1)
		}
	case "left", "h":
		if m.page > 0 {
			return m, m.loadPage(m.page - 1)
		}
	}
	m.follow()
	return m, nil
}

// follow scrolls the list as little as it takes to keep the cursor's row
// and the body expanded under it in view. Only line counts are needed, so
// no row is rendered.
func (m *Model) follow() {
	if !m.listed() {
		return
	}
	n := len(m.activeBody())
	m.scroll = widget.Follow(m.scroll, m.cursor, m.cursor+n, len(m.commits)+n, m.listHeight())
}

// View renders the tab, exactly as tall as the height set: the list,
// windowed to keep the cursor in view, and under a history of more than one
// page a blank line and the page indicator.
func (m Model) View() string {
	switch {
	case !m.shown():
		return text.Fit(m.styles.Note.Render("Loading…"), m.height)
	case m.err != nil:
		return text.Fit(m.styles.Note.Render("Failed to load history:\n"+m.err.Error()), m.height)
	case len(m.commits) == 0:
		return text.Fit(m.styles.Note.Render("(no commits)"), m.height)
	}
	body := strings.Join(m.window(m.scroll, m.listHeight()), "\n")
	if !m.MultiPage() {
		return body
	}
	return body + "\n\n" + m.styles.Page.Indicator(m.page, m.page > 0, m.hasNext)
}

// listHeight is how many lines of the list fit above the page indicator.
func (m Model) listHeight() int {
	if m.MultiPage() {
		return max(m.height-2, 1)
	}
	return m.height
}

// The list is one row per commit, with the active commit's body expanded
// below its row, fenced by a blank line above and below.

// activeBody is the expanded body of the active commit: its lines fenced by
// blank ones, or nil when it has no body.
func (m Model) activeBody() []string {
	if m.cursor >= len(m.commits) {
		return nil
	}
	body := m.body(m.commits[m.cursor])
	if len(body) == 0 {
		return nil
	}
	return append(append([]string{""}, body...), "")
}

// window renders height lines of the list from offset, padded with blank
// lines. Only the commit rows in view are rendered.
func (m Model) window(offset, height int) []string {
	out := make([]string, 0, height)
	body := m.activeBody()
	line := 0 // the list line the next row is on
	for i, c := range m.commits {
		if line >= offset+height {
			break
		}
		active := i == m.cursor
		if line >= offset {
			out = append(out, m.row(c, active))
		}
		line++
		if active {
			for _, l := range body {
				if line >= offset {
					out = append(out, l)
				}
				line++
			}
		}
	}
	return text.Window(out, 0, height)
}

// row renders one commit's row: a cursor marker, short hash and subject,
// with the date at the right edge. A collapsed commit that has a message body
// gets a dim "…" marker right after the subject; the active commit omits it
// (its body is expanded below instead).
func (m Model) row(c git.Commit, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.Cursor.Render("> ")
	}
	hash := git.ShortHash(c.Hash)
	date := c.Committer.When.Format(text.DateLayout)

	more := !active && hasBody(c)
	// The subject gets what is left after the hash and the date, keeping
	// at least two columns before the date.
	room := m.width - (2 + len(hash) + 1) - (2 + len(date))
	if more {
		room -= 2 // " …"
	}
	left := marker + m.styles.Hash.Render(hash) + " " + m.styles.Subject.Render(widget.Truncate(c.Subject, room))
	if more {
		left += " " + m.styles.More.Render("…")
	}
	gap := max(m.width-lipgloss.Width(left)-len(date), 2)
	return left + strings.Repeat(" ", gap) + m.styles.Date.Render(date)
}

// body renders a commit's message body as indented lines, or nil when the
// message is a single line. The lines are wrapped to the width so long
// paragraphs do not overflow; a body over maxBody is cut. The last body laid
// out is kept.
func (m Model) body(c git.Commit) []string {
	if !hasBody(c) {
		return nil
	}
	if b := m.bodies; b != nil && b.hash == c.Hash && b.width == m.width {
		return b.lines
	}
	// Under the subject: past "> ", the hash and a space.
	indent := strings.Repeat(" ", 2+len(git.ShortHash(c.Hash))+1)
	body, cut := c.Body, ""
	if len(body) > maxBody {
		body = strings.ToValidUTF8(body[:maxBody], "")
		cut = m.styles.More.Render("(cut: " + strconv.Itoa(len(c.Body)-len(body)) + " more bytes)")
	}
	wrapped := m.styles.Body.Width(max(m.width-len(indent), 1)).Render(body)
	lines := strings.Split(wrapped, "\n")
	if cut != "" {
		lines = append(lines, cut)
	}
	for i, l := range lines {
		lines[i] = indent + l
	}
	if m.bodies != nil {
		*m.bodies = bodyCache{hash: c.Hash, width: m.width, lines: lines}
	}
	return lines
}

// hasBody reports whether a commit's message has more than its subject line.
func hasBody(c git.Commit) bool {
	return strings.TrimSpace(c.Body) != ""
}

// Hints are the tab's key hints.
func (m Model) Hints() []keyhint.Binding {
	hints := []keyhint.Binding{keyhint.Bind("enter", "view rev").Dropped(1), keyhint.Bind("d", "diff").Dropped(1)}
	if m.MultiPage() {
		hints = append(hints, keyhint.Bind("←/→ h/l", "page").Dropped(2))
	}
	return hints
}
