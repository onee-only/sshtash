// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"path"
	"strconv"
	"strings"
	"unicode/utf8"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/util/highlight"
	"github.com/onee-only/sshtash/internal/git"
)

// The file view is opened from the Code tab and takes its place: the header and
// control row stay, the tab bar gives way to the file's path, and the content
// area shows the file. It has keys of its own, and esc closes it, returning to
// the Code tab with the cursor on the file.
//
// Text files are syntax-highlighted: shown first as plain text, then recolored
// once a background tokenisation finishes. Control characters are not replaced.

const (
	// fileMaxSize caps how large a file is loaded; anything bigger is
	// reported instead of being read into memory.
	fileMaxSize = 1 << 20
	// binarySniffLen is how much of a file is searched for a NUL byte to
	// decide it is binary, as git does.
	binarySniffLen = 8000
	// tabWidth is the tab stop width text is expanded to.
	tabWidth = 4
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
	key  string // codeKey(rev, path) the content was loaded for ("" = not loaded)
	err  error

	kind   fileKind
	size   int      // bytes
	lines  []string // text lines, tabs expanded (fileText)
	raw    string   // the text as stored, for Markdown rendering (fileText)
	target string   // the symlink target, or the submodule's commit

	spans   [][]highlight.Span // per-line syntax spans, nil when not highlighted
	colored []string           // lines painted for the current background

	wrap     bool // soft-wrap long lines instead of scrolling sideways
	rendered bool // show Markdown rendered rather than as source
	mdWidth  int  // glamour width the rendered view was built for

	restore int // line to scroll to once the content loads (going back)
}

// fileHighlightedMsg carries the result of tokenising an open file in the
// background, keyed so a stale reply (the user moved to another file) is
// dropped.
type fileHighlightedMsg struct {
	id    uint64
	key   string // codeKey(rev, path) the spans are for
	spans [][]highlight.Span
	err   error
}

// fileLoadedMsg is the reply to loadFileCmd. When the file does not exist at
// the revision (it was removed, or is a directory there), missing is set and
// dir is its nearest ancestor directory that does.
type fileLoadedMsg struct {
	id      uint64
	rev     string
	path    string
	entry   git.TreeEntry
	content []byte
	err     error
	missing bool
	dir     string
}

// openFile shows the file at p.
func (m Model) openFile(p string) (Model, tea.Cmd) {
	m.stopHighlight()
	m.file = fileState{path: p}
	return m, m.ensureTabLoaded()
}

// closeFile leaves the file view for the Code tab, listing the file's
// directory with the cursor on the file.
func (m Model) closeFile() (Model, tea.Cmd) {
	p := m.file.path
	m.stopHighlight()
	m.file = fileState{}
	m.tab = tabCode
	return m.showInCode(parentDir(p), p)
}

// showInCode lists dir in the Code tab with the cursor on the entry at
// selected, using the listing already loaded when it is the right one.
func (m Model) showInCode(dir, selected string) (Model, tea.Cmd) {
	m.codePath, m.codeSelect = dir, selected
	if m.codeKey == codeKey(m.rev, dir) {
		for i, e := range m.codeEntries {
			if e.Path == selected {
				m.codeCursor = i
				break
			}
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

// loadFileCmd loads the open file at the pinned revision. The file is found
// by listing its directory, so it works the same whether it was just picked
// in the Code tab or is being restored at another revision.
func (m *Model) loadFileCmd() tea.Cmd {
	id := track(&m.req.file)
	g, rev, p := m.git, m.rev, m.file.path
	return func() tea.Msg {
		msg := fileLoadedMsg{id: id, rev: rev, path: p}
		entries, err := g.Tree(rev, parentDir(p))
		if err != nil && !errors.Is(err, git.ErrPathNotFound) {
			msg.err = err
			return msg
		}
		var entry *git.TreeEntry
		for i := range entries {
			if entries[i].Path == p && entries[i].Kind != git.EntryDir {
				entry = &entries[i]
				break
			}
		}
		if entry == nil {
			msg.missing = true
			msg.dir = existingDir(g, rev, parentDir(p), err == nil)
			return msg
		}
		msg.entry = *entry
		if entry.Kind != git.EntrySubmodule {
			msg.content, msg.err = g.Blob(entry.Hash, fileMaxSize)
		}
		return msg
	}
}

// existingDir returns dir, or its nearest ancestor, that exists at rev. known
// says dir itself is already known to exist.
func existingDir(g Git, rev, dir string, known bool) string {
	if known {
		return dir
	}
	for dir != "" {
		dir = parentDir(dir)
		if _, err := g.Tree(rev, dir); err == nil {
			return dir
		}
	}
	return ""
}

// applyFile stores a loaded file and lays it out in the viewport. A file
// that no longer exists closes the view, listing its nearest existing
// directory in the Code tab.
func (m Model) applyFile(msg fileLoadedMsg) (Model, tea.Cmd) {
	if msg.missing {
		m.stopHighlight()
		m.file = fileState{}
		m.tab = tabCode
		return m.showInCode(msg.dir, childOn(msg.dir, msg.path))
	}

	f := m.file
	f.key = codeKey(msg.rev, msg.path)
	f.err = msg.err
	f.size = len(msg.content)
	f.lines, f.raw, f.target = nil, "", ""
	f.spans, f.colored = nil, nil
	switch {
	case msg.err != nil:
	case msg.entry.Kind == git.EntrySubmodule:
		f.kind, f.target = fileSubmodule, msg.entry.Hash
	case msg.entry.Kind == git.EntrySymlink:
		f.kind, f.target = fileSymlink, string(msg.content)
	case len(msg.content) == 0:
		f.kind = fileEmpty
	case isBinary(msg.content):
		f.kind = fileBinary
	default:
		f.kind = fileText
		f.raw = string(msg.content)
		f.lines = textLines(f.raw)
	}
	m.file = f
	m.layoutFile(true)
	m.fileVP.SetYOffset(m.file.restore)
	m.file.restore = 0
	// Show plain text now and highlight in the background, if the file has a
	// known language.
	return m, m.highlightCmd()
}

// highlightCmd tokenises the open text file in the background, if it has a
// recognised language, cancelling any tokenisation still running for the
// file shown before. It returns nil when nothing should be highlighted.
func (m *Model) highlightCmd() tea.Cmd {
	m.stopHighlight()
	if m.file.kind != fileText {
		return nil
	}
	lexer := highlight.Detect(m.file.path, m.file.raw)
	if lexer == nil {
		return nil
	}
	id := track(&m.req.highlight)
	key, lines := m.file.key, m.file.lines
	ctx, cancel := context.WithCancel(context.Background())
	m.highlightStop = cancel
	return func() tea.Msg {
		spans, err := highlight.Tokenise(ctx, lexer, lines)
		return fileHighlightedMsg{id: id, key: key, spans: spans, err: err}
	}
}

// stopHighlight cancels the tokenisation running for the open file, if any:
// the user has moved to another file, revision or screen, so its result
// would be dropped anyway.
func (m *Model) stopHighlight() {
	if m.highlightStop != nil {
		m.highlightStop()
		m.highlightStop = nil
	}
}

// applyHighlight stores syntax spans for the open file and recolors it, keeping
// the scroll position. A stale or failed reply is ignored, leaving plain text.
func (m Model) applyHighlight(msg fileHighlightedMsg) (Model, tea.Cmd) {
	if msg.err != nil || msg.key != m.file.key {
		return m, nil
	}
	m.stopHighlight() // done; releases the context
	m.file.spans = msg.spans
	m.recolorFile()
	m.layoutFile(true)
	return m, nil
}

// recolorFile paints the open file's spans for the current background. It is a
// no-op when the file has no spans (plain text).
func (m *Model) recolorFile() {
	if m.file.spans == nil {
		m.file.colored = nil
		return
	}
	m.file.colored = highlight.ThemeFor(m.dark).Render(m.file.spans)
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

// expandTabs replaces each tab with spaces up to the next tab stop.
func expandTabs(s string) string {
	if !strings.Contains(s, "\t") {
		return s
	}
	var b strings.Builder
	col := 0
	for _, r := range s {
		if r == '\t' {
			n := tabWidth - col%tabWidth
			b.WriteString(strings.Repeat(" ", n))
			col += n
			continue
		}
		b.WriteRune(r)
		col += ansi.StringWidth(string(r))
	}
	return b.String()
}

// markdown reports whether the file can be shown rendered.
func (f fileState) markdown() bool {
	if f.kind != fileText {
		return false
	}
	switch strings.ToLower(path.Ext(f.path)) {
	case ".md", ".markdown":
		return true
	}
	return false
}

// scrollsSideways reports whether the file view scrolls horizontally: text
// shown as source, not wrapped.
func (f fileState) scrollsSideways() bool {
	return f.kind == fileText && !f.rendered && !f.wrap
}

// layoutFile sizes the file viewport to the content area and, with reset or
// when the rendered Markdown's width is stale, refills it. A refill keeps the
// scroll position.
func (m *Model) layoutFile(reset bool) {
	m.fileVP.SetWidth(max(m.width, 1))
	m.fileVP.SetHeight(m.contentH)
	if !m.fileLoaded() {
		return
	}
	stale := m.file.rendered && m.file.mdWidth != max(m.width-2, 1)
	if !reset && !stale {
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
		vp.SetContent(m.styles.dim.Render(fileErrText(f)))
	case f.kind == fileText && f.rendered:
		vp.SetContent(m.renderMarkdown(f.raw))
		f.mdWidth = max(m.width-2, 1)
	case f.kind == fileText:
		vp.LeftGutterFunc = m.lineNumbers(len(f.lines))
		vp.SoftWrap = f.wrap
		if !f.wrap {
			vp.SetHorizontalStep(fileHorizontalStep)
		}
		lines := f.lines
		if f.colored != nil {
			lines = f.colored
		}
		vp.SetContentLines(lines)
	default:
		vp.SetContent(m.styles.dim.Render(fileNote(f)))
	}
	vp.SetYOffset(y)
}

// fileHorizontalStep is how many columns one sideways scroll moves.
const fileHorizontalStep = 6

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

// renderMarkdown renders Markdown with the README's renderer, or explains why
// it could not.
func (m *Model) renderMarkdown(raw string) string {
	r, err := m.markdownRenderer()
	if err == nil {
		var out string
		if out, err = r.Render(raw); err == nil {
			return strings.TrimRight(out, "\n")
		}
	}
	return m.styles.dim.Render("Failed to render Markdown:\n" + err.Error())
}

// fileErrText explains why a file could not be loaded.
func fileErrText(f *fileState) string {
	if errors.Is(f.err, git.ErrTooLarge) {
		return "File too large to display (over 1 MiB)."
	}
	return "Failed to load file:\n" + f.err.Error()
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
	case "r":
		if m.fileLoaded() && m.file.markdown() {
			m.file.rendered = !m.file.rendered
			m.fileVP.GotoTop()
			m.layoutFile(true)
		}
	}
	return m, nil
}

// fileBar replaces the tab bar while a file is open: the file's path and what
// it holds, over the same rule.
func (m Model) fileBar() string {
	bar := m.styles.filePath.Render("/" + m.file.path)
	if info := m.fileInfo(); info != "" {
		bar += "  " + m.styles.dim.Render(info)
	}
	rule := m.styles.tabRule.Render(strings.Repeat("─", m.maxWidth()))
	return bar + "\n" + rule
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
	if m.fileLoaded() && m.file.scrollsSideways() {
		hints = append(hints, keyhint.Bind("←/→", "pan"))
	}
	hints = append(hints, keyhint.Bind("g/G", "top/bottom"))
	if m.fileLoaded() && m.file.kind == fileText && !m.file.rendered {
		if m.file.wrap {
			hints = append(hints, keyhint.Bind("w", "no wrap"))
		} else {
			hints = append(hints, keyhint.Bind("w", "wrap"))
		}
	}
	if m.fileLoaded() && m.file.markdown() {
		if m.file.rendered {
			hints = append(hints, keyhint.Bind("r", "source"))
		} else {
			hints = append(hints, keyhint.Bind("r", "render"))
		}
	}
	hints = append(hints, keyhint.Bind("b", "branch/tag"))
	if m.remoteAddr != "" {
		hints = append(hints, keyhint.Bind("c", "copy remote"))
	}
	return append(hints, keyhint.Bind("esc", "close"))
}
