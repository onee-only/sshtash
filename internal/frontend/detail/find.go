// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"fmt"
	"slices"
	"sort"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/pane"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

// The file view can find text in the file shown as source. ":" opens an input
// on the path line; enter finds every match of what was typed and gives the
// matches a gray background, the current one yellow, and n/N move the current
// match. esc clears the find (and a second esc closes the file).
//
// A query is one line (the input turns newlines into spaces) and every line
// is searched on its own, so a match never spans lines. It is matched
// literally, ignoring case unless it has an upper-case letter.
//
// The matches are painted into the lines handed to the viewport: only the
// lines with a match are copied, and moving the current match repaints just
// the two lines involved. Find and blame are exclusive: finding turns blame
// off, and turning blame on clears the find.

// findLimit caps how many matches are kept, so a query matching nearly
// everything does not paint the whole file.
const findLimit = 10000

// findHit is one match: its line and the cells [col, end) it covers there.
type findHit struct {
	line, col, end int
}

// newFindInput is the input a query is typed into.
func newFindInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 256
	ti.SetWidth(findInputWidth)
	st := ti.Styles()
	st.Cursor.Blink = false
	ti.SetStyles(st)
	return ti
}

// startFind opens the find input, seeded with the current query so it can be
// refined. A file that is not text only gets a note.
func (m Model) startFind() (Model, tea.Cmd) {
	if !m.fileLoaded() || m.file.err != nil {
		return m, nil
	}
	if m.file.kind != browse.Text {
		m.fileNotice = "Nothing to find in " + kindName(m.file.kind) + "."
		return m, nil
	}
	m.file.finding = true
	m.findInput.SetValue(m.file.findQuery)
	m.findInput.CursorEnd()
	return m, m.findInput.Focus()
}

// handleFindKey handles keys while a query is typed: enter finds it, esc
// gives up and keeps the previous find, and the rest edit the query.
func (m Model) handleFindKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.file.finding = false
		m.findInput.Blur()
		return m, nil
	case "enter":
		m.file.finding = false
		m.findInput.Blur()
		m.find(m.findInput.Value())
		return m, nil
	}
	var cmd tea.Cmd
	m.findInput, cmd = m.findInput.Update(msg)
	return m, cmd
}

// find looks for q in the open file and moves to the first match at or below
// the top of the view. An empty q clears the find. Markdown shown rendered
// switches to its source, and blame is turned off.
func (m *Model) find(q string) {
	if q == "" {
		m.clearFind()
		return
	}
	if !m.fileLoaded() || m.file.kind != browse.Text {
		return
	}
	m.file.blame = false
	if m.file.rendered {
		m.file.rendered = false
		m.fileVP.GotoTop()
	}
	m.file.findQuery, m.file.findCur = q, 0
	m.file.findFor = "" // search again, even for the same query
	m.layoutFile(true)  // finds, and lays out the source
	if first := m.firstHitInView(); first != 0 {
		m.moveHit(first)
		return
	}
	m.revealHit()
}

// clearFind drops the query and its matches.
func (m *Model) clearFind() {
	if m.file.findQuery == "" {
		return
	}
	m.file.findQuery, m.file.findCur = "", 0
	m.file.findFor, m.file.findHits, m.file.findMore, m.file.findShown = "", nil, false, nil
	m.layoutFile(true)
}

// syncFind searches the loaded content for the query, unless it already has:
// after a reload at another revision the matches are found again.
func (m *Model) syncFind() {
	f := &m.file
	if f.findQuery == "" || f.findFor == f.findQuery {
		return
	}
	f.findHits, f.findMore = findHits(f.lines, f.findQuery)
	f.findFor = f.findQuery
	if f.findCur >= len(f.findHits) {
		f.findCur = 0
	}
}

// findActive reports whether the open file shows matches.
func (m Model) findActive() bool {
	return m.file.findQuery != "" && m.fileLoaded() && m.file.kind == browse.Text && !m.file.rendered
}

// findLines are the lines the viewport shows with the matches painted: base
// shared, with the lines that have a match replaced.
func (m *Model) findLines(base []string) []string {
	f := &m.file
	shown := slices.Clone(base)
	for i := 0; i < len(f.findHits); {
		l := f.findHits[i].line
		shown[l] = m.paintLine(base[l], l)
		for i < len(f.findHits) && f.findHits[i].line == l {
			i++
		}
	}
	if f.pad != "" {
		shown[f.widest] = m.paintLine(base[f.widest], f.widest)
	}
	f.findShown = shown
	return shown
}

// paintLine paints the matches on line l of base, adding the sideways
// scrolling pad (see pane.SidePad) when l is the widest line.
func (m *Model) paintLine(base string, l int) string {
	out := m.paintMatches(base, l)
	if l == m.file.widest {
		out += m.file.pad
	}
	return out
}

// paintMatches paints the matches on line l of base, which is the line as
// shown: plain, or painted by the highlighter.
func (m *Model) paintMatches(base string, l int) string {
	hits := m.file.findHits
	first := sort.Search(len(hits), func(i int) bool { return hits[i].line >= l })
	last := first
	for last < len(hits) && hits[last].line == l {
		last++
	}
	if first == last {
		return base
	}
	if printableASCII(m.file.lines[l]) {
		if out, ok := m.paintASCII(base, first, last); ok {
			return out
		}
	}
	var ranges []lipgloss.Range
	for i := first; i < last; i++ {
		style := m.styles.findHit
		if i == m.file.findCur {
			style = m.styles.findCurrent
		}
		ranges = append(ranges, lipgloss.NewRange(hits[i].col, hits[i].end, style))
	}
	return lipgloss.StyleRanges(base, ranges...)
}

// paintASCII paints matches first to last on base, a line whose text is
// printable ASCII, so a byte of text is a cell. It is lipgloss.StyleRanges
// made cheap: one walk over the line, instead of measuring it for every
// match. A match is opened after a reset, so no attribute of the text leaks
// into it, and after it the escape sequences seen since the line's last reset
// are replayed, so the text goes on in its own style. It reports false if
// base has an escape sequence other than a style (SGR) one.
func (m *Model) paintASCII(base string, first, last int) (string, bool) {
	hits := m.file.findHits
	var b strings.Builder
	b.Grow(len(base) + (last-first)*(len(m.styles.findCurrentOpen)+16))
	state := 0 // where the escape sequences since the last reset start
	var seqs []string
	cell, hit, in := 0, first, false
	for i := 0; i < len(base); {
		if base[i] == ansi.ESC {
			n := sgrLen(base[i:])
			if n == 0 {
				return "", false
			}
			seq := base[i : i+n]
			if seq == ansi.ResetStyle || seq == "\x1b[0m" {
				state = len(seqs)
			}
			seqs = append(seqs, seq)
			if !in {
				b.WriteString(seq)
			}
			i += n
			continue
		}
		if !in && hit < last && cell == hits[hit].col {
			open := m.styles.findHitOpen
			if hit == m.file.findCur {
				open = m.styles.findCurrentOpen
			}
			b.WriteString(ansi.ResetStyle)
			b.WriteString(open)
			in = true
		}
		b.WriteByte(base[i])
		cell++
		i++
		if in && cell == hits[hit].end {
			b.WriteString(ansi.ResetStyle)
			for _, seq := range seqs[state:] {
				b.WriteString(seq)
			}
			in = false
			hit++
		}
	}
	if in {
		b.WriteString(ansi.ResetStyle)
	}
	return b.String(), true
}

// sgrLen is the length of the SGR sequence ("ESC [ params m") s starts with,
// or 0 if it does not start with one.
func sgrLen(s string) int {
	if len(s) < 3 || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s); i++ {
		switch c := s[i]; {
		case c == 'm':
			return i + 1
		case c != ';' && c != ':' && (c < '0' || c > '9'):
			return 0
		}
	}
	return 0
}

// printableASCII reports whether s is all printable ASCII: no control
// characters, and every byte one cell wide.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// moveHit makes the match delta away the current one, wrapping around, and
// scrolls to it. Only the lines of the old and new match are repainted.
func (m *Model) moveHit(delta int) {
	f := &m.file
	if !m.findActive() || len(f.findHits) == 0 || f.findShown == nil {
		return
	}
	old := f.findCur
	f.findCur = (old + delta + len(f.findHits)) % len(f.findHits)
	base := f.lines
	if f.colored != nil {
		base = f.colored
	}
	// The viewport holds findShown itself (SetContentLines keeps the slice
	// it is given), so repainting its lines in place is enough: painting
	// does not change a line's width, which SetContentLines would measure
	// again over the whole file.
	for _, l := range []int{f.findHits[old].line, f.findHits[f.findCur].line} {
		f.findShown[l] = m.paintLine(base[l], l)
	}
	m.revealHit()
}

// contentWidth is how many cells of a line the file viewport shows beside its
// gutter.
func (m Model) contentWidth() int {
	vp := m.fileVP
	gutter := 0
	if vp.LeftGutterFunc != nil {
		gutter = ansi.StringWidth(vp.LeftGutterFunc(viewport.GutterContext{}))
	}
	return max(vp.Width()-gutter, 1)
}

// rowStarts is, when lines wrap, the viewport row each line starts on: every
// line takes as many rows as it wraps to. It is nil when lines do not wrap,
// where a line's row is its index.
func (m Model) rowStarts() []int {
	if !m.file.wrap {
		return nil
	}
	cw := m.contentWidth()
	starts := make([]int, len(m.file.lines))
	row := 0
	for i, l := range m.file.lines {
		starts[i] = row
		row += max(1, (ansi.StringWidth(l)+cw-1)/cw)
	}
	return starts
}

// hitRow is the viewport row a match starts on, which with wrapping may be a
// continuation row of its line. starts is rowStarts.
func (m Model) hitRow(h findHit, starts []int) int {
	if starts == nil {
		return h.line
	}
	return starts[h.line] + h.col/m.contentWidth()
}

// firstHitInView is the first match at or below the top of the view, or the
// first match when there is none below.
func (m Model) firstHitInView() int {
	y, starts := m.fileVP.YOffset(), m.rowStarts()
	for i, h := range m.file.findHits {
		if m.hitRow(h, starts) >= y {
			return i
		}
	}
	return 0
}

// revealHit scrolls the current match into view: to the middle of the screen
// when it is off it, and sideways when it is past either edge.
func (m *Model) revealHit() {
	f := &m.file
	if !m.findActive() || len(f.findHits) == 0 {
		return
	}
	h := f.findHits[f.findCur]
	vp := &m.fileVP
	if row, y, height := m.hitRow(h, m.rowStarts()), vp.YOffset(), vp.Height(); row < y || row >= y+height {
		vp.SetYOffset(row - height/2)
	}
	if f.wrap {
		return
	}
	cw, x := m.contentWidth(), vp.XOffset()
	switch {
	case h.end <= cw:
		vp.SetXOffset(0)
	case h.col < x || h.end > x+cw:
		vp.SetXOffset(h.col - pane.HorizontalStep)
	}
}

// findInfo is the find's state for the path line: the input while a query is
// typed, else the query and where the current match is among them.
func (m Model) findInfo() string {
	f := m.file
	switch {
	case f.finding:
		return m.styles.findLabel.Render("find") + " " + m.findInput.View()
	case !m.findActive():
		return ""
	}
	where := "no matches"
	if len(f.findHits) > 0 {
		where = fmt.Sprintf("%d/%d", f.findCur+1, len(f.findHits))
		if f.findMore {
			where += "+"
		}
	}
	query := strconv.Quote(widget.Truncate(f.findQuery, findQueryWidth))
	return m.styles.findLabel.Render("find") + " " + m.styles.findQuery.Render(query) + m.styles.dim.Render(": "+where)
}

const (
	// findQueryWidth is how much of the query the path line shows.
	findQueryWidth = 24
	// findInputWidth is the widest the find input gets, and
	// findInputMinWidth the narrowest, however small the screen.
	findInputWidth    = 32
	findInputMinWidth = 8
)

// sizeFindInput fits the find input to the screen, leaving the path line room
// for some of the path.
func (m *Model) sizeFindInput() {
	// The gap after the path, the label and the space after it, and the
	// cursor.
	label := ansi.StringWidth(m.styles.findLabel.Render("find"))
	room := m.maxWidth() - text.MinPathWidth - 2 - label - 1 - 1
	m.findInput.SetWidth(min(max(room, findInputMinWidth), findInputWidth))
}

// findHits finds q in every line, in order, at most findLimit of them. It
// reports whether there were more. Case is ignored unless q has an
// upper-case letter. Matches do not overlap.
func findHits(lines []string, q string) ([]findHit, bool) {
	fold := !strings.ContainsFunc(q, unicode.IsUpper)
	var hits []findHit
	for i, l := range lines {
		ascii := printableASCII(l)
		for off := 0; off < len(l); {
			start, end := indexIn(l[off:], q, fold)
			if start < 0 {
				break
			}
			start, end = start+off, end+off
			col, w := start, end-start // a byte is a cell
			if !ascii {
				col, w = ansi.StringWidth(l[:start]), ansi.StringWidth(l[start:end])
			}
			if w > 0 {
				if len(hits) == findLimit {
					return hits, true
				}
				hits = append(hits, findHit{line: i, col: col, end: col + w})
			}
			off = max(end, start+1)
		}
	}
	return hits, false
}

// indexIn is the byte range of the first match of q in s, or -1, -1. With
// fold, case is ignored; the match may then differ from q in byte length.
func indexIn(s, q string, fold bool) (int, int) {
	if !fold {
		if i := strings.Index(s, q); i >= 0 {
			return i, i + len(q)
		}
		return -1, -1
	}
	if isASCII(q) {
		lq := strings.ToLower(q)
		for i := 0; i+len(lq) <= len(s); i++ {
			if hasPrefixASCIIFold(s[i:], lq) {
				return i, i + len(lq)
			}
		}
		return -1, -1
	}
	for i := 0; i < len(s); {
		if n, ok := prefixFold(s[i:], q); ok {
			return i, i + n
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return -1, -1
}

// isASCII reports whether s is all ASCII.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// hasPrefixASCIIFold reports whether s starts with lq (lower-case ASCII),
// ignoring ASCII case.
func hasPrefixASCIIFold(s, lq string) bool {
	for j := 0; j < len(lq); j++ {
		c := s[j]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lq[j] {
			return false
		}
	}
	return true
}

// prefixFold reports whether s starts with q ignoring case (Unicode simple
// folding), and how many bytes of s that prefix takes.
func prefixFold(s, q string) (int, bool) {
	n := 0
	for _, qr := range q {
		if n >= len(s) {
			return 0, false
		}
		sr, size := utf8.DecodeRuneInString(s[n:])
		if !foldEqual(sr, qr) {
			return 0, false
		}
		n += size
	}
	return n, true
}

// foldEqual reports whether a and b are the same letter up to case.
func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}
