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
// revision (Unload) and loads it there (Load). The view's place, for going
// back to it later, is a Place.
package file

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/find"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/markdown"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/pane"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/git"
)

// Reader is the part of a repository the view reads; *git.Repository
// satisfies it.
type Reader interface {
	browse.Reader
	Blame(ctx context.Context, rev, path string) ([]git.BlameHunk, error)
}

// Highlighter paints lines in the lexer's language for the background (see
// highlight.Highlight, the default).
type Highlighter func(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool) ([]string, error)

// CloseMsg asks the screen to close the view, which was showing Path.
type CloseMsg struct{ Path string }

// MissingMsg says the revision has no file at Path (it was removed, or is a
// directory there); Dir is its nearest ancestor directory that the revision
// has, for the screen to list in its place.
type MissingMsg struct{ Path, Dir string }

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

// key identifies a piece of content made in the background: what it is
// made from (the content's key), at which width and for which background.
// The zero key is nothing.
type key struct {
	id    string
	width int
	dark  bool
}

// jobs numbers the background jobs, process-wide, so a reply meant for
// another copy of the view, or another view, never matches.
var jobs atomic.Uint64

// Model is the file view. Its zero value is not usable; build it with New. It
// starts closed.
type Model struct {
	ctx       context.Context
	styles    Styles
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

	// The background jobs: the load's number (0 = none), and the
	// highlight's and the blame's numbers, cancels and what they are for.
	loading   uint64
	paintJob  uint64
	paintStop context.CancelFunc
	painting  key
	blameJob  uint64
	blameStop context.CancelFunc
	blaming   string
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

	colored []string // lines painted for color; nil while plain
	color   key      // what colored was painted for (also set when painting failed)
	md      string   // the rendered Markdown, for mdKey
	mdKey   key      // what md was rendered at
	mdDoing key      // the render in flight
	mdJob   uint64   // its job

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
	renderedMsg struct {
		job uint64
		key key
		out string
		err error
	}
	blamedMsg struct {
		job   uint64
		key   string // the content the blame is for
		hunks []git.BlameHunk
		err   error
	}
)

// New builds a closed file view whose jobs run in ctx.
func New(ctx context.Context, st Styles) Model {
	return Model{
		ctx: ctx, styles: st, highlight: highlight.Highlight,
		painter: find.NewPainter(st.FindHit, st.FindCurrent),
		vp:      viewport.New(), input: newFindInput(),
		width: 1, height: 1,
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
	p := Place{Path: m.path, Blame: m.blame, Line: m.line}
	if m.loaded() {
		p.Offset = m.vp.YOffset()
	}
	return p
}

// Close closes the view, cancelling its jobs.
func (m Model) Close() Model {
	m = m.Unload()
	m.input.Blur()
	m.path, m.from, m.fromRev = "", git.TreeEntry{}, ""
	m.wrap, m.rendered, m.blame, m.line, m.narrow, m.pad = false, false, false, 0, false, ""
	m.finding, m.query, m.cur = false, "", 0
	return m
}

// Unload drops the content, for the screen to load the file at another
// revision, cancelling the jobs made for it. The file, its modes and its find
// are kept.
func (m Model) Unload() Model {
	m.stopPaint()
	m.stopBlame()
	m.content, m.restore, m.loading, m.rev = content{}, 0, 0, ""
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
	if m.path == "" || rev == "" || (m.rev == rev && (m.loaded() || m.loading != 0)) {
		return m, nil
	}
	m.git, m.rev = r, rev
	m.loading = jobs.Add(1)
	ctx, job, p := m.ctx, m.loading, m.path
	var entry *git.TreeEntry
	if m.fromRev == rev {
		e := m.from
		entry = &e
	}
	return m, func() tea.Msg {
		msg := loadedMsg{job: job, path: p}
		f, err := browse.ReadFile(ctx, r, rev, p, entry)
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
	c := content{key: k, err: err, kind: f.Kind, size: f.Size, target: f.Target}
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

// Finding reports whether a query is being typed: every key is the input's.
func (m Model) Finding() bool { return m.finding }

// loaded reports whether the content is loaded for the revision.
func (m Model) loaded() bool {
	return m.path != "" && m.rev != "" && m.key == contentKey(m.rev, m.path)
}

// Update handles keys while the view is open (esc and q included), pastes
// into the find's input, and the replies to the view's jobs.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case loadedMsg:
		if msg.job != m.loading || m.loading == 0 {
			return m, nil
		}
		m.loading = 0
		return m.applyLoad(msg)
	case paintedMsg:
		if msg.job != m.paintJob || m.paintJob == 0 {
			return m, nil
		}
		m.applyPaint(msg)
	case renderedMsg:
		if msg.job != m.mdJob || m.mdJob == 0 {
			return m, nil // another view's
		}
		m.mdDoing, m.mdJob = key{}, 0
		m.applyRender(msg)
	case blamedMsg:
		if msg.job != m.blameJob || m.blameJob == 0 {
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
		return m, func() tea.Msg { return MissingMsg{Path: msg.path, Dir: msg.dir} }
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

// Work starts the background jobs the file as shown is missing (its
// rendering, its highlight and its blame) and cancels those it no longer
// needs.
func (m Model) Work() (Model, tea.Cmd) {
	var cmds []tea.Cmd
	// One render at a time, as the README's (see readme.Model.Work).
	if want := m.renderWant(); want != (key{}) && want != m.mdKey && m.mdDoing == (key{}) {
		m.mdDoing, m.mdJob = want, jobs.Add(1)
		raw, job := m.raw, m.mdJob
		cmds = append(cmds, func() tea.Msg {
			out, err := markdown.Render(raw, want.width, want.dark)
			return renderedMsg{job: job, key: want, out: out, err: err}
		})
	}
	switch want := m.paintWant(); {
	case want == m.color || want == (key{}):
		m.stopPaint()
	case want != m.painting:
		cmds = append(cmds, m.startPaint(want))
	}
	switch want := m.blameWant(); {
	case want == "" || m.blamed:
		m.stopBlame()
	case want != m.blaming:
		cmds = append(cmds, m.startBlame(want))
	}
	return m, tea.Batch(cmds...)
}

// paintWant is what the file should be painted for: itself on the current
// background, or the zero key when it is not to be highlighted.
func (m Model) paintWant() key {
	if !m.loaded() || m.kind != browse.Text || m.lexer == nil {
		return key{}
	}
	return key{id: m.key, dark: m.dark}
}

// startPaint highlights the file for want in the background.
func (m *Model) startPaint(want key) tea.Cmd {
	m.stopPaint()
	ctx, cancel := context.WithCancel(m.ctx)
	m.paintJob, m.paintStop, m.painting = jobs.Add(1), cancel, want
	paint, lexer, lines, job := m.highlight, m.lexer, m.lines, m.paintJob
	return func() tea.Msg {
		painted, err := paint(ctx, lexer, lines, want.dark)
		return paintedMsg{job: job, key: want, lines: painted, err: err}
	}
}

// stopPaint cancels the running highlight, if any: the user has moved to
// another file, revision or background, so its result would be dropped.
func (m *Model) stopPaint() {
	if m.paintStop != nil {
		m.paintStop()
	}
	m.paintJob, m.paintStop, m.painting = 0, nil, key{}
}

// applyPaint shows the painted lines, keeping the scroll position. A failed
// highlight leaves the file plain, and is not tried again.
func (m *Model) applyPaint(msg paintedMsg) {
	if msg.key != m.paintWant() {
		return
	}
	m.stopPaint() // done; releases the context
	m.colored, m.color = msg.lines, msg.key
	m.layout(true)
}

// renderWant is what the file's rendered Markdown should be, or the zero key
// when it is not shown rendered.
func (m Model) renderWant() key {
	if !m.loaded() || !m.rendered || !m.markdown() {
		return key{}
	}
	return key{id: m.key, width: markdown.Width(m.width), dark: m.dark}
}

// applyRender shows the rendered Markdown, if it is for the file as shown
// now.
func (m *Model) applyRender(msg renderedMsg) {
	if msg.key != m.renderWant() {
		return
	}
	m.md, m.mdKey = msg.out, msg.key
	if msg.err != nil {
		m.md = m.styles.Note.Render("Failed to render Markdown:\n" + msg.err.Error())
	}
	m.layout(true)
}

// isMarkdown reports whether a file at p is Markdown, by its extension.
func isMarkdown(p string) bool {
	switch strings.ToLower(path.Ext(p)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// markdown reports whether the file can be shown rendered.
func (m Model) markdown() bool {
	return m.kind == browse.Text && isMarkdown(m.path)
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
	if !reset || !m.loaded() {
		return
	}

	vp := &m.vp
	y := vp.YOffset()
	m.rows = pane.Rows{}
	vp.LeftGutterFunc = viewport.NoGutter
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.SetXOffset(0)

	switch {
	case m.err != nil:
		vp.SetContent(m.styles.Note.Render(errText(m.err)))
	case m.kind == browse.Text && m.rendered && m.md == "":
		vp.SetContent(m.styles.Note.Render("Rendering…"))
	case m.kind == browse.Text && m.rendered:
		// Until a render for the current width arrives, the last one is
		// shown.
		vp.SetContent(m.md)
	case m.kind == browse.Text:
		m.narrow = m.blameNarrow()
		vp.LeftGutterFunc = m.gutter()
		if !m.wrap {
			vp.SetHorizontalStep(pane.HorizontalStep)
		}
		lines := m.base()
		m.shown, m.pad = nil, pane.SidePad(vp, m.wrap)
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

// base is the text's lines as shown before the find paints them: colored
// once highlighted.
func (m Model) base() []string {
	if m.colored != nil {
		return m.colored
	}
	return m.lines
}

// lineNumbers is the gutter for a text file of total lines: right-aligned
// numbers and a rule, blank on wrapped continuation lines.
func (m Model) lineNumbers(total int) viewport.GutterFunc {
	digits := len(strconv.Itoa(total))
	style := m.styles.LineNumber
	return func(c viewport.GutterContext) string {
		if c.Soft {
			return style.Render(strings.Repeat(" ", digits) + " │ ")
		}
		return style.Render(fmt.Sprintf("%*d │ ", digits, c.Index+1))
	}
}

// gutter is the gutter of a text file: the line numbers, led by the blame
// column when it is shown.
func (m Model) gutter() viewport.GutterFunc {
	numbers := m.lineNumbers(len(m.lines))
	if !m.blameShown() {
		return numbers
	}
	hunks, narrow, cursor := m.hunks, m.narrow, m.line
	return func(c viewport.GutterContext) string {
		return m.blameLabel(hunks, c.Index, c.Soft, narrow, c.Index == cursor) + numbers(c)
	}
}

// errText explains why a file could not be loaded.
func errText(err error) string {
	if errors.Is(err, git.ErrTooLarge) {
		return "File too large to display (" + browse.TooLarge + ")."
	}
	return "Failed to load file:\n" + err.Error()
}

// kindNote is what the view shows for a file that is not text.
func kindNote(k browse.Kind, target string) string {
	switch k {
	case browse.Empty:
		return "(empty file)"
	case browse.Binary:
		return "Binary file not shown."
	case browse.Symlink:
		return "Symbolic link to " + target
	case browse.Submodule:
		return "Submodule at commit " + target
	}
	return ""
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
		return m, m.toggleBlame()
	case "d":
		if m.rev != "" {
			commit, p := m.rev, m.path
			return m, func() tea.Msg { return DiffMsg{Commit: commit, Path: p} }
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

// Bar is what replaces the screen's tab bar while the view is open: the
// path line and a rule. notice, if any, is shown on the path line.
func (m Model) Bar(notice string) string {
	return m.pathLine(notice) + "\n" + m.styles.Rule.Render(strings.Repeat("─", m.width))
}

// BarHeight is how many lines Bar renders, without rendering it: the path
// line and the rule.
func (m Model) BarHeight() int { return 2 }

// segment is a part of the path line after the path. drop orders which are
// left out when the line is too narrow, the highest first; 0 is kept.
type segment struct {
	text string
	drop int
}

// pathLine is the path line, fitted to the width: the file's path, then
// what the file holds, the blame's state, notice, and the find. When it does
// not fit, the blame's state and then the file's summary are left out, and
// then the path loses its leading directories ("…/dir/file.go"). The notice
// and the find are always kept, since they answer what the user just did.
func (m Model) pathLine(notice string) string {
	var segs []segment
	add := func(s string, drop int) {
		if s != "" {
			segs = append(segs, segment{s, drop})
		}
	}
	dim := func(s string) string {
		if s == "" {
			return "" // Render would not return it empty
		}
		return m.styles.Note.Render(s)
	}
	add(dim(m.info()), 1)
	add(dim(m.blameInfo()), 2)
	add(dim(notice), 0)
	add(m.findInfo(), 0)
	width := func() int {
		w := 0
		for _, s := range segs {
			w += 2 + ansi.StringWidth(s.text)
		}
		return w
	}
	p := "/" + m.path
	for ansi.StringWidth(p)+width() > m.width {
		drop := -1
		for i, s := range segs {
			if s.drop > 0 && (drop < 0 || s.drop > segs[drop].drop) {
				drop = i
			}
		}
		if drop < 0 {
			break
		}
		segs = slices.Delete(segs, drop, drop+1)
	}
	out := m.styles.Path.Render(text.TruncateLeft(p, max(m.width-width(), text.MinPathWidth)))
	for _, s := range segs {
		out += "  " + s.text
	}
	return out
}

// info summarises the loaded file for the path line: its line count and
// size for text, its size for other blobs.
func (m Model) info() string {
	if !m.loaded() || m.err != nil {
		return ""
	}
	switch m.kind {
	case browse.Text:
		unit := "lines"
		if len(m.lines) == 1 {
			unit = "line"
		}
		return fmt.Sprintf("%d %s · %s", len(m.lines), unit, formatSize(m.size))
	case browse.Binary, browse.Empty:
		return formatSize(m.size)
	}
	return ""
}

// formatSize is a byte count for display, in binary units.
func formatSize(n int) string {
	switch {
	case n < 1<<10:
		return fmt.Sprintf("%d B", n)
	case n < 1<<20:
		return fmt.Sprintf("%.1f KiB", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%.1f MiB", float64(n)/(1<<20))
	}
}

// View renders the content area, exactly as tall as the height set.
func (m Model) View() string {
	if !m.loaded() {
		return text.Fit(m.styles.Note.Render("Loading…"), m.height)
	}
	return text.Fit(m.vp.View(), m.height)
}

// Hints are the key hints while the view is open; extra, the screen's own,
// go before the last (esc).
func (m Model) Hints(extra ...keyhint.Binding) []keyhint.Binding {
	if m.finding {
		return []keyhint.Binding{keyhint.Bind("enter", "find"), keyhint.Bind("esc", "cancel")}
	}
	hints := []keyhint.Binding{keyhint.Bind("↑/↓", "scroll")}
	if m.blameShown() {
		hints = []keyhint.Binding{keyhint.Bind("↑/↓", "line"), keyhint.Bind("enter", "open commit").Dropped(1), keyhint.Bind("d", "its diff").Dropped(1)}
	}
	loaded := m.loaded()
	isText := loaded && m.kind == browse.Text
	if loaded && m.scrollsSideways() {
		hints = append(hints, keyhint.Bind("←/→", "pan").Dropped(3))
	}
	hints = append(hints, keyhint.Bind("g/G", "top/bottom").Dropped(6))
	if isText && !m.rendered {
		desc := "wrap"
		if m.wrap {
			desc = "no wrap"
		}
		hints = append(hints, keyhint.Bind("w", desc).Dropped(2))
	}
	if isText {
		desc := "blame"
		if m.blameShown() {
			desc = "no blame"
		}
		hints = append(hints, keyhint.Bind("a", desc).Dropped(1))
		if m.findActive() && len(m.hits) > 0 {
			hints = append(hints, keyhint.Bind("n/N", "next/prev").Dropped(1))
		}
		if !m.blameShown() {
			hints = append(hints, keyhint.Bind(":", "find").Dropped(1))
		}
	}
	if loaded && m.markdown() && !m.blameShown() {
		desc := "render"
		if m.rendered {
			desc = "source"
		}
		hints = append(hints, keyhint.Bind("r", desc).Dropped(1))
	}
	hints = append(hints, keyhint.Bind("d", "diff").Dropped(5))
	hints = append(hints, extra...)
	if m.query != "" {
		return append(hints, keyhint.Bind("esc/q", "clear find"))
	}
	return append(hints, keyhint.Bind("esc/q", "close"))
}
