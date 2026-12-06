// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package file is the detail screen's file view: one file at the screen's
// pinned revision, with its path line in place of the tab bar.
//
// A file is read and classified off the UI goroutine. Text is shown plain at
// once, then syntax-highlighted in the background; rendered Markdown ("r") is
// built in the background too, and so is the blame ("a", see blame.go).
// After every update the screen calls Work, which starts what the file as
// shown is missing and cancels what it no longer needs; a reply is kept only
// if it is still wanted. Control characters are not replaced.
//
// The view talks to the screen through messages: esc (or q) asks it to close
// the view (CloseMsg) once there is no find to clear, a file the revision
// does not have asks it to list the nearest directory instead (MissingMsg),
// "d" asks for a diff (DiffMsg), enter on a blamed line for the commit that
// last changed it (JumpMsg), and notes on what a key could not do are shown
// by the screen until the next key (NoticeMsg).
//
// The file, its display modes, its find and whether blame is on are kept
// across revisions: the screen unloads the content when it pins another
// revision (Reset) and loads it there (Load). The view's place, for going
// back to it later, is a Place.
package file

import (
	"context"
	"errors"
	"slices"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/find"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/markdown"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/pane"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
)

// Reader is the part of a repository the view reads; *git.Repository
// satisfies it.
type Reader interface {
	browse.Reader
	Blame(ctx context.Context, rev, path string) ([]git.BlameHunk, error)
}

// Highlighter paints lines in the lexer's language for the background (see
// highlight.Highlight, the default, within the view's RenderSize).
type Highlighter func(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error)

// CloseMsg asks the screen to close the view, which was showing Path.
type CloseMsg struct{ Path string }

// MissingMsg says the revision Rev has no file at Path (it was removed, or
// is a directory there); Dir is its nearest ancestor directory that Rev
// has, for the screen to list in its place.
type MissingMsg struct{ Rev, Path, Dir string }

// DiffMsg asks the screen for the diff of Commit, opened on Path.
type DiffMsg struct{ Commit, Path string }

// JumpMsg asks the screen to move to Commit, keeping the file open there;
// Offset is where the view was scrolled to, to give back to Restore once
// the screen has moved.
type JumpMsg struct {
	Commit string
	Offset int
}

// NoticeMsg is a note for the screen to show on the path line (see Bar)
// until the next key.
type NoticeMsg struct{ Text string }

// Place is where the view was left: the file (Path "" for none), the line
// scrolled to, and whether blame was on with its cursor on Line.
type Place struct {
	Path   string
	Offset int
	Blame  bool
	Line   int
}

// Styles are the view's styles.
type Styles struct {
	Note        lipgloss.Style // dim notes
	Path        lipgloss.Style // the file's path
	Rule        lipgloss.Style // the rule under the path line
	LineNumber  lipgloss.Style // the gutter
	BlameCursor lipgloss.Style // the blame column on the cursor's line
	Hash        lipgloss.Style // a commit's hash in the blame column
	Author      lipgloss.Style // its author
	Date        lipgloss.Style // its date
	FindHit     lipgloss.Style // a match of the find
	FindCurrent lipgloss.Style // the current match
	FindLabel   lipgloss.Style // "find" on the path line, as a banner
	FindQuery   lipgloss.Style // the query on the path line
}

// key identifies the content's highlight: what it is made from (the
// content's key), and for which background. The zero key is nothing.
type key struct {
	id   string
	dark bool
}

// Model is the file view. Its zero value is not usable; build it with New. It
// starts closed.
type Model struct {
	ctx       context.Context
	styles    Styles
	limits    limits.Limits
	painter   find.Painter
	highlight Highlighter

	width, height int
	dark          bool
	vp            viewport.Model
	input         textinput.Model // the find's query, while it is typed

	git Reader
	rev string // the revision the file is loaded at ("" until Load)

	path string // "" while closed
	// from is the Code entry the file was opened from, valid at fromRev,
	// so loading it there needs no directory listing.
	from    git.TreeEntry
	fromRev string

	wrap     bool      // soft-wrap long lines instead of scrolling sideways
	laid     int       // the width the lines were last laid out at
	rows     pane.Rows // where the text's lines are in the viewport
	rendered bool      // show Markdown rendered rather than as source
	// blame is whether the blame column is on (see blame.go), and line the
	// line its cursor is on.
	blame   bool
	line    int
	restore int // the line to scroll to once the content loads
	// narrow is whether the viewport's blame column was laid out without
	// the author, so a resize across blameWideMin lays it out again.
	narrow bool
	// pad is appended to the widest line while lines do not wrap, so the
	// viewport lets it scroll to the line's end (see pane.SidePad).
	pad string

	// The find (see find.go): whether a query is being typed, the query
	// found ("" = none), and which of its matches is current.
	finding bool
	query   string
	cur     int

	content // the loaded content; the zero value while it loads

	// The background jobs: the load, and the highlight and the blame,
	// with what they are for.
	loading  job.Job
	paintJob job.Job
	painting key
	blameJob job.Job
	blaming  string
	// The Markdown renders: not the content's, so that dropping the
	// content (Reset) does not forget the one in flight.
	renders markdown.Renders
}

// content is a file as loaded at one revision, with what is made from it in
// the background.
type content struct {
	key    string // contentKey(rev, path) it was loaded for ("" = not loaded)
	err    error
	kind   browse.Kind
	size   int          // bytes
	lines  []string     // text lines, tabs expanded (browse.Text)
	widest int          // the index of the widest line
	raw    string       // the text as stored, kept for rendering Markdown
	target string       // the symlink's target, or the submodule's commit
	lexer  chroma.Lexer // the text's language; nil when it is not highlighted

	colored []string     // lines painted for color; nil while plain
	color   key          // what colored was painted for (also set when painting failed)
	md      string       // the rendered Markdown, for mdKey
	mdKey   markdown.Key // what md was rendered at

	hunks    []git.BlameHunk // the blame, once blamed
	blamed   bool            // the blame has arrived (hunks or blameErr)
	blameErr error

	findFor string     // the query hits are for ("" = not searched)
	hits    []find.Hit // its matches, in order
	more    bool       // there were more than find.Limit matches
	shown   []string   // the lines given to the viewport, matches painted
}

// contentKey identifies a file at a revision.
func contentKey(rev, p string) string { return rev + "\x00" + p }

// The replies to the background jobs.
type (
	loadedMsg struct {
		job     uint64
		path    string
		content content
		missing bool
		dir     string
	}
	paintedMsg struct {
		job   uint64
		key   key
		lines []string
		err   error
	}
	blamedMsg struct {
		job   uint64
		key   string // the content the blame is for
		hunks []git.BlameHunk
		err   error
	}
)

// New builds a closed file view whose jobs run in ctx, within l.
func New(ctx context.Context, st Styles, l limits.Limits) Model {
	return Model{
		ctx:    ctx,
		styles: st,
		limits: l,
		highlight: func(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error) {
			return highlight.Highlight(ctx, lexer, lines, dark, l.RenderSize)
		},
		painter: find.NewPainter(st.FindHit, st.FindCurrent),
		vp:      viewport.New(),
		input:   newFindInput(),
		width:   1,
		height:  1,
		renders: markdown.Renders{
			MaxBytes: l.RenderSize,
			Slots:    l.Renders,
		},
	}
}

// WithHighlighter has the view paint text with h.
func (m Model) WithHighlighter(h Highlighter) Model {
	m.highlight = h
	return m
}

// SetDark sets the terminal's background; Work then repaints for it.
func (m Model) SetDark(dark bool) Model {
	m.dark = dark
	return m
}

// SetSize sets the width of the screen and the height of the content area.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.sizeInput()
	m.layout(false)
	return m
}

// Open shows the file at p, with every mode off; Load then loads it.
func (m Model) Open(p string) Model {
	m = m.Close()
	m.path = p
	return m
}

// OpenEntry shows the file of a Code entry listed at rev, which spares
// loading it there a directory listing.
func (m Model) OpenEntry(e git.TreeEntry, rev string) Model {
	m = m.Open(e.Path)
	m.from, m.fromRev = e, rev
	return m
}

// Resume shows the file where it was left (see Place), closing the view if
// it was closed.
func (m Model) Resume(p Place) Model {
	if p.Path == "" {
		return m.Close()
	}
	m = m.Open(p.Path)
	m.restore, m.blame, m.line = p.Offset, p.Blame, p.Line
	return m
}

// Place is where the view is, to Resume it later.
func (m Model) Place() Place {
	if m.path == "" {
		return Place{}
	}
	p := Place{
		Path:  m.path,
		Blame: m.blame,
		Line:  m.line,
	}
	if m.loaded() {
		p.Offset = m.vp.YOffset()
	}
	return p
}

// Close closes the view, cancelling its jobs.
func (m Model) Close() Model {
	m = m.Reset()
	m.input.Blur()
	m.path, m.from, m.fromRev = "", git.TreeEntry{}, ""
	m.wrap, m.rendered, m.blame, m.line, m.narrow, m.pad = false, false, false, 0, false, ""
	m.finding, m.query, m.cur = false, "", 0
	return m
}

// Reset drops the content, for the screen to load the file at another
// revision, cancelling the jobs made for it. The file, its modes and its find
// are kept.
func (m Model) Reset() Model {
	m.stopPaint()
	m.stopBlame()
	m.loading.Stop()
	m.content, m.restore, m.rev = content{}, 0, ""
	return m
}

// Restore scrolls the view to offset once the content loads.
func (m Model) Restore(offset int) Model {
	m.restore = offset
	return m
}

// Load loads the file at rev through r, unless it is loaded there or
// loading already. A file not opened from a listing at rev is looked up in
// its directory.
func (m Model) Load(r Reader, rev string) (Model, tea.Cmd) {
	if m.path == "" || rev == "" || (m.rev == rev && (m.loaded() || m.loading.Running())) {
		return m, nil
	}
	m.git, m.rev = r, rev
	m.loading.Stop()
	var ctx context.Context
	m.loading, ctx = job.Start(m.ctx)
	id, p, maxSize := m.loading.ID(), m.path, m.limits.FileSize
	var entry *git.TreeEntry
	if m.fromRev == rev {
		e := m.from
		entry = &e
	}
	return m, func() tea.Msg {
		msg := loadedMsg{
			job:  id,
			path: p,
		}
		f, err := browse.ReadFile(ctx, r, rev, p, entry, maxSize)
		var missing *browse.MissingError
		if errors.As(err, &missing) {
			msg.missing, msg.dir = true, missing.Dir
			return msg
		}
		msg.content = readContent(contentKey(rev, p), p, f, err)
		return msg
	}
}

// readContent prepares a file read for the view (or the error reading it):
// text is split into lines, and its language detected.
func readContent(k, p string, f browse.File, err error) content {
	c := content{
		key:    k,
		err:    err,
		kind:   f.Kind,
		size:   f.Size,
		target: f.Target,
	}
	if err != nil || f.Kind != browse.Text {
		return c
	}
	s := string(f.Data)
	c.lines = text.Lines(s)
	c.widest = text.Widest(c.lines)
	c.lexer = highlight.Detect(p, s)
	if isMarkdown(p) {
		c.raw = s
	}
	return c
}

// IsOpen reports whether a file is shown.
func (m Model) IsOpen() bool { return m.path != "" }

// Path is the file shown, "" for none.
func (m Model) Path() string { return m.path }

// Typing reports whether a query is being typed: every key is the input's.
func (m Model) Typing() bool { return m.finding }

// loaded reports whether the content is loaded for the revision.
func (m Model) loaded() bool {
	return m.path != "" && m.rev != "" && m.key == contentKey(m.rev, m.path)
}

// Update handles keys while the view is open (esc and q included), pastes
// into the find's input, and the replies to the view's jobs.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if !m.loading.Is(msg.job) {
			return m, nil
		}
		m.loading.Stop()
		return m.applyLoad(msg)
	case paintedMsg:
		if !m.paintJob.Is(msg.job) {
			return m, nil
		}
		m.applyPaint(msg)
	case markdown.RenderedMsg:
		if !m.renders.Done(msg) {
			return m, nil // another view's
		}
		m.applyRender(msg)
	case blamedMsg:
		if !m.blameJob.Is(msg.job) {
			return m, nil
		}
		m.applyBlame(msg)
	case tea.PasteMsg:
		if m.finding {
			var cmd tea.Cmd
			m.input, cmd = m.input.Update(msg)
			return m, cmd
		}
	case tea.KeyPressMsg:
		switch {
		case m.path == "":
		case m.finding:
			return m.findKey(msg)
		default:
			return m.press(msg)
		}
	}
	return m, nil
}

// applyLoad shows a loaded file, where it is to be scrolled to.
func (m Model) applyLoad(msg loadedMsg) (Model, tea.Cmd) {
	if msg.missing {
		missing := MissingMsg{
			Rev:  m.rev,
			Path: msg.path,
			Dir:  msg.dir,
		}
		return m, func() tea.Msg { return missing }
	}
	m.stopPaint()
	m.content = msg.content
	m.line = max(min(m.line, len(m.lines)-1), 0)
	m.layout(true)
	m.vp.SetYOffset(m.restore)
	m.restore = 0
	m.revealCursor()
	return m, nil
}

// scrollsSideways reports whether the view scrolls horizontally: text shown
// as source, not wrapped.
func (m Model) scrollsSideways() bool {
	return m.kind == browse.Text && !m.rendered && !m.wrap
}

// layout sizes the viewport and, with reset, refills it, keeping the scroll
// position.
func (m *Model) layout(reset bool) {
	m.vp.SetWidth(m.width)
	m.vp.SetHeight(m.height)
	if m.blameShown() && m.narrow != m.blameNarrow() {
		reset = true
	}
	if m.wrap && m.laid != m.width {
		reset = true // wrapped to another width, the rows are cut wrong
	}
	if !reset || !m.loaded() {
		return
	}
	m.laid = m.width

	vp := &m.vp
	y := vp.YOffset()
	m.rows = pane.Rows{}
	pane.Clear(vp)

	switch {
	case m.err != nil:
		vp.SetContent(m.styles.Note.Render(errText(m.err, m.limits)))
	case m.kind == browse.Text && m.rendered && m.md == "":
		vp.SetContent(m.styles.Note.Render("Rendering…"))
	case m.kind == browse.Text && m.rendered:
		// Until a render for the current width arrives, the last one is
		// shown.
		vp.SetContent(m.md)
	case m.kind == browse.Text:
		m.narrow = m.blameNarrow()
		lines := m.base()
		m.shown, m.pad = nil, pane.Code(vp, m.gutter(), m.wrap)
		switch {
		case m.findActive():
			m.syncFind()
			lines = m.findLines(lines)
		case m.pad != "":
			lines = slices.Clone(lines)
			lines[m.widest] += m.pad
		}
		m.rows = pane.SetLines(vp, lines, m.wrap)
	default:
		vp.SetContent(m.styles.Note.Render(kindNote(m.kind, m.target)))
	}
	vp.SetYOffset(y)
}

// notice is a command that asks the screen to show s.
func notice(s string) tea.Cmd {
	return func() tea.Msg { return NoticeMsg{Text: s} }
}

// press handles a key while the view is open and no query is typed.
func (m Model) press(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "q": // a step back: the find, then the view
		if m.query != "" {
			m.clearFind()
			return m, nil
		}
		p := m.path
		return m, func() tea.Msg { return CloseMsg{Path: p} }
	}
	if m.blameShown() {
		if m, cmd, ok := m.blameKey(msg); ok {
			return m, cmd
		}
	}
	if pane.ScrollKey(&m.vp, msg.String()) {
		return m, nil
	}
	switch msg.String() {
	case "w":
		if m.loaded() && m.kind == browse.Text && !m.rendered {
			m.wrap = !m.wrap
			m.layout(true)
		}
	case "a":
		cmd := m.toggleBlame()
		return m, cmd
	case "d":
		if m.rev != "" {
			commit, p := m.rev, m.path
			return m, func() tea.Msg {
				return DiffMsg{
					Commit: commit,
					Path:   p,
				}
			}
		}
	case ":":
		return m.startFind()
	case "n":
		m.moveHit(1)
	case "N":
		m.moveHit(-1)
	case "r":
		if m.loaded() && m.markdown() {
			m.rendered = !m.rendered
			if m.rendered {
				m.clearFind() // the find is for the source
			}
			m.vp.GotoTop()
			m.layout(true)
		}
	}
	return m, nil
}
