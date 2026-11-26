// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/util/highlight"
	"github.com/onee-only/sshtash/internal/git"
)

// The file view is opened from the Code tab and takes its place: the header and
// control row stay, the tab bar gives way to the file's path, and the content
// area shows the file. It has keys of its own, and esc or q closes it,
// returning to the Code tab with the cursor on the file.
//
// A file is read and classified off the UI goroutine. Text is shown plain at
// once, then syntax-highlighted in the background; rendered Markdown is built
// in the background too. Control characters are not replaced.

const (
	// binarySniffLen is how much of a file is searched for a NUL byte to
	// decide it is binary, as git does.
	binarySniffLen = 8000
	// tabWidth is the tab stop width text is expanded to.
	tabWidth = 4
	// fileHorizontalStep is how many columns one sideways scroll moves.
	fileHorizontalStep = 6
)

// fileKind is what a loaded file turned out to be, which decides how it is
// shown.
type fileKind int

const (
	fileText fileKind = iota
	fileEmpty
	fileBinary
	fileSymlink
	fileSubmodule
)

// fileState is the open file. path is "" when no file is open.
type fileState struct {
	path string
	// from is the Code entry the file was opened from, valid at fromKey, so
	// loading it needs no directory listing.
	from    git.TreeEntry
	fromKey string

	wrap     bool // soft-wrap long lines instead of scrolling sideways
	rendered bool // show Markdown rendered rather than as source
	// blame is whether the blame column is on (see blame.go), and line the
	// line its cursor is on. Both are kept across revisions, not files.
	blame   bool
	line    int
	restore int // line to scroll to once the content loads (going back)
	// narrow is whether the viewport's blame column was laid out without the
	// author, so a resize across blameWideMin lays it out again.
	narrow bool
	// pad is appended to the widest line while lines do not wrap, so the
	// viewport lets it scroll to the line's end (see sidePad).
	pad string

	// Find (see find.go): whether a query is being typed, the query found
	// ("" = none), and which of its matches is current.
	finding   bool
	findQuery string
	findCur   int

	fileContent // the loaded content; the zero value while it loads
}

// fileContent is a file as loaded for one revision, with what is derived from
// it in the background.
type fileContent struct {
	key    string // codeKey(rev, path) the content was loaded for ("" = not loaded)
	err    error
	kind   fileKind
	size   int          // bytes
	lines  []string     // text lines, tabs expanded (fileText)
	widest int          // the index of the widest line
	raw    string       // the text as stored, kept for Markdown rendering
	target string       // the symlink target, or the submodule's commit
	lexer  chroma.Lexer // the text's language; nil when it is not highlighted

	colored []string  // lines painted for colorKey; nil while plain
	color   renderKey // what colored was painted for (also set when painting failed)
	md      string    // the rendered Markdown, for mdKey
	mdKey   renderKey // what md was rendered at
	mdDoing renderKey // the Markdown render in flight

	hunks    []git.BlameHunk // the blame, once blamed
	blamed   bool            // the blame has arrived (hunks or blameErr)
	blameErr error

	findFor   string    // the query findHits are for ("" = not searched)
	findHits  []findHit // its matches, in order
	findMore  bool      // there were more than findLimit matches
	findShown []string  // the lines given to the viewport, matches painted
}

// renderKey identifies a piece of content rendered in the background: what it
// is (a revision, or codeKey of a file), at which width and for which
// background. The zero key is nothing.
type renderKey struct {
	id    string
	width int
	dark  bool
}

// fileLoadedMsg is the reply to loadFileCmd. When the file does not exist at
// the revision (it was removed, or is a directory there), missing is set and
// dir is its nearest ancestor directory that does.
type fileLoadedMsg struct {
	id      uint64
	path    string
	content fileContent
	missing bool
	dir     string
}

// fileHighlightedMsg carries the painted lines of an open file, highlighted in
// the background.
type fileHighlightedMsg struct {
	id    uint64
	key   renderKey // the file and background the lines are for
	lines []string
	err   error
}

// openFile shows the file at p.
func (m Model) openFile(p string) (Model, tea.Cmd) {
	m.stopHighlight()
	m.file = fileState{path: p}
	return m, m.ensureTabLoaded()
}

// openEntry shows the file of a Code entry listed for the pinned revision,
// which spares loading it a directory listing.
func (m Model) openEntry(e git.TreeEntry) (Model, tea.Cmd) {
	m.stopHighlight()
	m.file = fileState{path: e.Path, from: e, fromKey: codeKey(m.rev, e.Path)}
	return m, m.ensureTabLoaded()
}

// closeFile leaves the file view for the Code tab, listing the file's
// directory with the cursor on the file.
func (m Model) closeFile() (Model, tea.Cmd) {
	p := m.file.path
	return m.leaveFile(parentDir(p), p)
}

// leaveFile closes the file view for the Code tab, listing dir with the cursor
// on the entry at selected, using the listing already loaded when it is the
// right one.
func (m Model) leaveFile(dir, selected string) (Model, tea.Cmd) {
	m.stopHighlight()
	m.file = fileState{}
	m.tab = tabCode
	m.codePath, m.codeSelect = dir, selected
	if m.codeKey == codeKey(m.rev, dir) {
		if i := entryIndex(m.codeEntries, selected); i >= 0 {
			m.codeCursor = i
		}
		m.codeSelect = ""
	}
	return m, m.ensureTabLoaded()
}

// fileLoaded reports whether the open file's content is loaded for the
// pinned revision.
func (m Model) fileLoaded() bool {
	return m.file.path != "" && m.rev != "" && m.file.key == codeKey(m.rev, m.file.path)
}

// loadFileCmd reads and classifies the open file at the pinned revision. A
// file not opened from the listing is found by listing its directory, so it
// is loaded the same way when it is being restored at another revision.
func (m *Model) loadFileCmd() tea.Cmd {
	id := track(&m.req.rev.file)
	g, rev, p := m.git, m.rev, m.file.path
	from, known := m.file.from, m.file.fromKey == codeKey(rev, p)
	return func() tea.Msg {
		msg := fileLoadedMsg{id: id, path: p}
		if !known {
			entries, err := g.Tree(rev, parentDir(p))
			if err != nil && !errors.Is(err, git.ErrPathNotFound) {
				msg.content = fileContent{key: codeKey(rev, p), err: err}
				return msg
			}
			i := entryIndex(entries, p)
			if i < 0 || entries[i].Kind == git.EntryDir {
				msg.missing = true
				msg.dir = parentDir(p)
				if err != nil { // the directory is gone too
					msg.dir, _, _ = nearestTree(g, rev, msg.dir)
				}
				return msg
			}
			from = entries[i]
		}
		var data []byte
		var err error
		if from.Kind != git.EntrySubmodule {
			data, err = g.Blob(from.Hash, maxBlobSize)
		}
		msg.content = readContent(codeKey(rev, p), p, from, data, err)
		return msg
	}
}

// readContent classifies a file's data (or the error reading it) into what
// the view shows.
func readContent(key, p string, e git.TreeEntry, data []byte, err error) fileContent {
	f := fileContent{key: key, err: err, size: len(data)}
	switch {
	case err != nil:
	case e.Kind == git.EntrySubmodule:
		f.kind, f.target = fileSubmodule, e.Hash
	case e.Kind == git.EntrySymlink:
		f.kind, f.target = fileSymlink, string(data)
	case len(data) == 0:
		f.kind = fileEmpty
	case isBinary(data):
		f.kind = fileBinary
	default:
		text := string(data)
		f.kind = fileText
		f.lines = textLines(text)
		f.widest = widestLine(f.lines)
		f.lexer = highlight.Detect(p, text)
		if isMarkdown(p) {
			f.raw = text
		}
	}
	return f
}

// applyFile stores a loaded file and lays it out in the viewport. A file
// that no longer exists closes the view, listing its nearest existing
// directory in the Code tab.
func (m Model) applyFile(msg fileLoadedMsg) (Model, tea.Cmd) {
	if msg.missing {
		m, cmd := m.leaveFile(msg.dir, childOn(msg.dir, msg.path))
		m.codeMissing = msg.path
		return m, cmd
	}
	m.stopHighlight()
	m.file.fileContent = msg.content
	m.file.line = max(min(m.file.line, len(m.file.lines)-1), 0)
	m.layoutFile(true)
	m.fileVP.SetYOffset(m.file.restore)
	m.file.restore = 0
	m.revealCursor()
	return m, nil
}

// highlightWant is what the open file should be painted for: itself on the
// current background, or the zero key when it is not to be highlighted.
func (m Model) highlightWant() renderKey {
	if !m.fileLoaded() || m.file.kind != fileText || m.file.lexer == nil {
		return renderKey{}
	}
	return renderKey{id: m.file.key, dark: m.dark}
}

// highlightCmd highlights the open text file in the background, cancelling
// any highlight still running. It returns nil when nothing should be
// highlighted.
func (m *Model) highlightCmd() tea.Cmd {
	m.stopHighlight()
	want := m.highlightWant()
	if want == (renderKey{}) {
		return nil
	}
	id := track(&m.req.rev.highlight)
	lexer, lines := m.file.lexer, m.file.lines
	ctx, cancel := context.WithCancel(context.Background())
	m.highlightStop, m.highlighting = cancel, want
	return func() tea.Msg {
		painted, err := highlight.Highlight(ctx, lexer, lines, want.dark)
		return fileHighlightedMsg{id: id, key: want, lines: painted, err: err}
	}
}

// stopHighlight cancels the highlight running for the open file, if any: the
// user has moved to another file, revision or screen, so its result would be
// dropped anyway.
func (m *Model) stopHighlight() {
	if m.highlightStop != nil {
		m.highlightStop()
	}
	m.highlightStop, m.highlighting = nil, renderKey{}
	m.req.rev.highlight = 0
}

// applyHighlight shows the painted lines of the open file, keeping the scroll
// position. A reply for another file or background is ignored; a failed one
// leaves the file plain.
func (m Model) applyHighlight(msg fileHighlightedMsg) (Model, tea.Cmd) {
	if msg.key != m.highlightWant() {
		return m, nil
	}
	m.stopHighlight() // done; releases the context
	m.file.colored, m.file.color = msg.lines, msg.key
	m.layoutFile(true)
	return m, nil
}

// fileMarkdownWant is what the open file's rendered Markdown should be, or
// the zero key when it is not shown rendered.
func (m Model) fileMarkdownWant() renderKey {
	if !m.fileLoaded() || !m.file.rendered || !m.file.markdown() {
		return renderKey{}
	}
	return renderKey{id: m.file.key, width: m.markdownWidth(), dark: m.dark}
}

// applyFileMarkdown shows the open file's rendered Markdown, if it is for the
// file as shown now.
func (m *Model) applyFileMarkdown(msg markdownRenderedMsg) {
	if msg.key != m.fileMarkdownWant() {
		return
	}
	m.file.md, m.file.mdKey, m.file.mdDoing = markdownText(m.styles, msg), msg.key, renderKey{}
	m.layoutFile(true)
}

// childOn returns the entry directly under dir on the way to p, so the Code
// cursor lands on the part of a missing path that still exists.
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

// isBinary reports whether content should not be shown as text: it has a NUL
// byte near the start (git's test), or it is not valid UTF-8.
func isBinary(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), binarySniffLen)], 0) >= 0 || !utf8.Valid(content)
}

// textLines splits text into lines for display: a final newline does not
// start another line, CRLF endings lose their CR, and tabs are expanded.
func textLines(s string) []string {
	s = strings.TrimSuffix(s, "\n")
	lines := strings.Split(s, "\n")
	for i, l := range lines {
		lines[i] = expandTabs(strings.TrimSuffix(l, "\r"))
	}
	return lines
}

// expandTabs replaces each tab with spaces up to the next tab stop, measuring
// the text between tabs in display cells.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for {
		seg, rest, tab := strings.Cut(s, "\t")
		b.WriteString(seg)
		col += ansi.StringWidth(seg)
		if !tab {
			return b.String()
		}
		n := tabWidth - col%tabWidth
		b.WriteString(strings.Repeat(" ", n))
		col += n
		s = rest
	}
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
func (f fileState) markdown() bool {
	return f.kind == fileText && isMarkdown(f.path)
}

// scrollsSideways reports whether the file view scrolls horizontally: text
// shown as source, not wrapped.
func (f fileState) scrollsSideways() bool {
	return f.kind == fileText && !f.rendered && !f.wrap
}

// layoutFile sizes the file viewport to the content area and, with reset,
// refills it, keeping the scroll position.
func (m *Model) layoutFile(reset bool) {
	m.fileVP.SetWidth(max(m.width, 1))
	m.fileVP.SetHeight(m.contentH)
	if m.blameShown() && m.file.narrow != m.blameNarrow() {
		reset = true
	}
	if !reset || !m.fileLoaded() {
		return
	}

	y := m.fileVP.YOffset()
	vp := &m.fileVP
	vp.LeftGutterFunc = viewport.NoGutter
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.SetXOffset(0)

	f := &m.file
	switch {
	case f.err != nil:
		vp.SetContent(m.styles.dim.Render(fileErrText(f.err)))
	case f.kind == fileText && f.rendered && f.md == "":
		vp.SetContent(m.styles.dim.Render("Rendering…"))
	case f.kind == fileText && f.rendered:
		// Until a render for the current width arrives, the last one is
		// shown.
		vp.SetContent(f.md)
	case f.kind == fileText:
		f.narrow = m.blameNarrow()
		vp.LeftGutterFunc = m.textGutter()
		vp.SoftWrap = f.wrap
		if !f.wrap {
			vp.SetHorizontalStep(fileHorizontalStep)
		}
		lines := f.lines
		if f.colored != nil {
			lines = f.colored
		}
		f.findShown, f.pad = nil, sidePad(vp, f.wrap)
		switch {
		case m.findActive():
			m.syncFind()
			lines = m.findLines(lines)
		case f.pad != "":
			lines = slices.Clone(lines)
			lines[f.widest] += f.pad
		}
		vp.SetContentLines(lines)
	default:
		vp.SetContent(m.styles.dim.Render(fileNote(f)))
	}
	vp.SetYOffset(y)
}

// sidePad is what to append to the widest line so the viewport can scroll to
// its end: the viewport stops sideways scrolling once the widest line's end
// reaches the viewport's right edge less the gutter's width, which hides the
// last cells of the line. Wrapped lines need none.
func sidePad(vp *viewport.Model, wrap bool) string {
	if wrap || vp.LeftGutterFunc == nil {
		return ""
	}
	return strings.Repeat(" ", ansi.StringWidth(vp.LeftGutterFunc(viewport.GutterContext{})))
}

// widestLine is the index of the widest of lines, the first of equals.
func widestLine(lines []string) int {
	widest, most := 0, -1
	for i, l := range lines {
		if w := ansi.StringWidth(l); w > most {
			widest, most = i, w
		}
	}
	return widest
}

// lineNumbers is the gutter for a text file of total lines: right-aligned
// numbers and a rule, blank on wrapped continuation lines.
func (m Model) lineNumbers(total int) viewport.GutterFunc {
	digits := len(strconv.Itoa(total))
	style := m.styles.lineNumber
	return func(c viewport.GutterContext) string {
		if c.Soft {
			return style.Render(strings.Repeat(" ", digits) + " │ ")
		}
		return style.Render(fmt.Sprintf("%*d │ ", digits, c.Index+1))
	}
}

// textGutter is the gutter of a text file: the line numbers, led by the blame
// column when it is shown.
func (m Model) textGutter() viewport.GutterFunc {
	numbers := m.lineNumbers(len(m.file.lines))
	if !m.blameShown() {
		return numbers
	}
	hunks, narrow, cursor := m.file.hunks, m.file.narrow, m.file.line
	return func(c viewport.GutterContext) string {
		return m.blameLabel(hunks, c.Index, c.Soft, narrow, c.Index == cursor) + numbers(c)
	}
}

// fileErrText explains why a file could not be loaded.
func fileErrText(err error) string {
	if errors.Is(err, git.ErrTooLarge) {
		return "File too large to display (" + tooLargeNote + ")."
	}
	return "Failed to load file:\n" + err.Error()
}

// fileNote is what the view shows for a file that is not text.
func fileNote(f *fileState) string {
	switch f.kind {
	case fileEmpty:
		return "(empty file)"
	case fileBinary:
		return "Binary file not shown."
	case fileSymlink:
		return "Symbolic link to " + f.target
	case fileSubmodule:
		return "Submodule at commit " + f.target
	}
	return ""
}

// handleFileKey scrolls the file view and toggles its display modes.
func (m Model) handleFileKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.blameShown() {
		if m, cmd, ok := m.handleBlameKey(msg); ok {
			return m, cmd
		}
	}
	vp := &m.fileVP
	switch msg.String() {
	case "up", "k":
		vp.ScrollUp(1)
	case "down", "j":
		vp.ScrollDown(1)
	case "pgup":
		vp.PageUp()
	case "pgdown":
		vp.PageDown()
	case "ctrl+u":
		vp.HalfPageUp()
	case "ctrl+d":
		vp.HalfPageDown()
	case "g", "home":
		vp.GotoTop()
	case "G", "end":
		vp.GotoBottom()
	case "left", "h":
		vp.ScrollLeft(fileHorizontalStep)
	case "right", "l":
		vp.ScrollRight(fileHorizontalStep)
	case "w":
		if m.fileLoaded() && m.file.kind == fileText && !m.file.rendered {
			m.file.wrap = !m.file.wrap
			m.layoutFile(true)
		}
	case "a":
		m.toggleBlame()
	case ":":
		return m.startFind()
	case "n":
		m.moveHit(1)
	case "N":
		m.moveHit(-1)
	case "r":
		if m.fileLoaded() && m.file.markdown() {
			m.file.rendered = !m.file.rendered
			if m.file.rendered {
				m.clearFind() // find is for the source
			}
			m.fileVP.GotoTop()
			m.layoutFile(true)
		}
	}
	return m, nil
}

// fileBar replaces the tab bar while a file is open: the file's path and what
// it holds, over the same rule. See pathLine for what gives way on a narrow
// screen.
func (m Model) fileBar() string {
	rule := m.styles.tabRule.Render(strings.Repeat("─", m.maxWidth()))
	return m.pathLine() + "\n" + rule
}

// barSegment is a part of the path line after the path. drop orders which
// are left out when the line is too narrow, the highest first; 0 is kept.
type barSegment struct {
	text string
	drop int
}

// pathLine is the path line, fitted to the screen width: the file's path,
// then what the file holds, the blame's state, a note, and the find. When it
// does not fit, the blame's state and then the file's summary are left out,
// and then the path loses its leading directories ("…/dir/file.go"). The note
// and the find are always kept, since they answer what the user just did.
func (m Model) pathLine() string {
	var segs []barSegment
	add := func(text string, drop int) {
		if text != "" {
			segs = append(segs, barSegment{text, drop})
		}
	}
	dim := func(s string) string {
		if s == "" {
			return "" // Render would not return it empty
		}
		return m.styles.dim.Render(s)
	}
	add(dim(m.fileInfo()), 1)
	add(dim(m.blameInfo()), 2)
	add(dim(m.fileNotice), 0)
	add(m.findInfo(), 0)
	width := func() int {
		w := 0
		for _, s := range segs {
			w += 2 + ansi.StringWidth(s.text)
		}
		return w
	}
	p := "/" + m.file.path
	for ansi.StringWidth(p)+width() > m.maxWidth() {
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
	out := m.styles.filePath.Render(truncateLeft(p, max(m.maxWidth()-width(), minPathWidth)))
	for _, s := range segs {
		out += "  " + s.text
	}
	return out
}

// minPathWidth is the least of the path the path line keeps.
const minPathWidth = 8

// truncateLeft shortens s to at most width cells by cutting its start,
// marked "…". A wide character cut in half goes whole.
func truncateLeft(s string, width int) string {
	w := ansi.StringWidth(s)
	switch {
	case w <= width:
		return s
	case width < 1:
		return ""
	}
	for n := w - width + 1; ; n++ {
		if rest := ansi.TruncateLeft(s, n, ""); ansi.StringWidth(rest) < width {
			return "…" + rest
		}
	}
}

// fileInfo summarises the loaded file for the path line: its line count and
// size for text, its size for other blobs.
func (m Model) fileInfo() string {
	if !m.fileLoaded() || m.file.err != nil {
		return ""
	}
	switch m.file.kind {
	case fileText:
		n := len(m.file.lines)
		unit := "lines"
		if n == 1 {
			unit = "line"
		}
		return fmt.Sprintf("%d %s · %s", n, unit, formatSize(m.file.size))
	case fileBinary, fileEmpty:
		return formatSize(m.file.size)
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

// fileView renders the file content area.
func (m Model) fileView(height int) string {
	if !m.fileLoaded() {
		return fitHeight(m.styles.dim.Render("Loading…"), height)
	}
	return fitHeight(m.fileVP.View(), height)
}

// fileHints are the key hints for the file view.
func (m Model) fileHints() []keyhint.Binding {
	hints := []keyhint.Binding{keyhint.Bind("↑/↓", "scroll")}
	if m.blameShown() {
		hints = []keyhint.Binding{keyhint.Bind("↑/↓", "line"), keyhint.Bind("enter", "open commit").Dropped(1)}
	}
	loaded := m.fileLoaded()
	text := loaded && m.file.kind == fileText
	if loaded && m.file.scrollsSideways() {
		hints = append(hints, keyhint.Bind("←/→", "pan").Dropped(3))
	}
	hints = append(hints, keyhint.Bind("g/G", "top/bottom").Dropped(6))
	if text && !m.file.rendered {
		desc := "wrap"
		if m.file.wrap {
			desc = "no wrap"
		}
		hints = append(hints, keyhint.Bind("w", desc).Dropped(2))
	}
	if text {
		desc := "blame"
		if m.blameShown() {
			desc = "no blame"
		}
		hints = append(hints, keyhint.Bind("a", desc).Dropped(1))
		if m.findActive() && len(m.file.findHits) > 0 {
			hints = append(hints, keyhint.Bind("n/N", "next/prev").Dropped(1))
		}
		if !m.blameShown() {
			hints = append(hints, keyhint.Bind(":", "find").Dropped(1))
		}
	}
	if loaded && m.file.markdown() && !m.blameShown() {
		desc := "render"
		if m.file.rendered {
			desc = "source"
		}
		hints = append(hints, keyhint.Bind("r", desc).Dropped(1))
	}
	hints = append(hints, keyhint.Bind("b", "branch/tag").Dropped(4))
	if m.remoteAddr != "" {
		hints = append(hints, keyhint.Bind("c", "copy remote").Dropped(5))
	}
	if m.file.findQuery != "" {
		return append(hints, keyhint.Bind("esc", "clear find"), keyhint.Bind("q", "close").Dropped(1))
	}
	return append(hints, keyhint.Bind("esc/q", "close"))
}
