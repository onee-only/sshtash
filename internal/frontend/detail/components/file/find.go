// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file

import (
	"fmt"
	"slices"
	"strconv"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/find"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/pane"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

// The view can find text in the file shown as source (see package find for
// how a query matches). ":" opens an input on the path line; enter finds
// every match of what was typed and gives the matches a gray background, the
// current one yellow, and n/N move the current match. esc clears the find
// (and a second esc closes the file). The input turns newlines into spaces.
//
// The matches are painted into the lines handed to the viewport: only the
// lines with a match are copied, and moving the current match repaints just
// the two lines involved. Find and blame are exclusive: finding turns blame
// off, and turning blame on clears the find.

const (
	// queryWidth is how much of the query the path line shows.
	queryWidth = 24
	// inputWidth is the widest the find input gets, and inputMinWidth the
	// narrowest, however small the screen.
	inputWidth    = 32
	inputMinWidth = 8
)

// newFindInput is the input a query is typed into.
func newFindInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 256
	ti.SetWidth(inputWidth)
	st := ti.Styles()
	st.Cursor.Blink = false
	ti.SetStyles(st)
	return ti
}

// sizeInput fits the find input to the width, leaving the path line room for
// some of the path.
func (m *Model) sizeInput() {
	// The gap after the path, the label and the space after it, and the
	// cursor.
	label := ansi.StringWidth(m.styles.FindLabel.Render("find"))
	room := m.width - text.MinPathWidth - 2 - label - 1 - 1
	m.input.SetWidth(min(max(room, inputMinWidth), inputWidth))
}

// startFind opens the find input, seeded with the current query so it can be
// refined. A file that is not text only gets a note.
func (m Model) startFind() (Model, tea.Cmd) {
	if !m.loaded() || m.err != nil {
		return m, nil
	}
	if m.kind != browse.Text {
		return m, notice("Nothing to find in " + kindName(m.kind) + ".")
	}
	m.finding = true
	m.input.SetValue(m.query)
	m.input.CursorEnd()
	return m, m.input.Focus()
}

// findKey handles keys while a query is typed: enter finds it, esc gives up
// and keeps the previous find, and the rest edit the query.
func (m Model) findKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m.finding = false
		m.input.Blur()
		return m, nil
	case "enter":
		m.finding = false
		m.input.Blur()
		m.find(m.input.Value())
		return m, nil
	}
	var cmd tea.Cmd
	m.input, cmd = m.input.Update(msg)
	return m, cmd
}

// find looks for q in the file and moves to the first match at or below the
// top of the view. An empty q clears the find. Markdown shown rendered
// switches to its source, and blame is turned off.
func (m *Model) find(q string) {
	if q == "" {
		m.clearFind()
		return
	}
	if !m.loaded() || m.kind != browse.Text {
		return
	}
	m.blame = false
	if m.rendered {
		m.rendered = false
		m.vp.GotoTop()
	}
	m.query, m.cur = q, 0
	m.findFor = "" // search again, even for the same query
	m.layout(true) // finds, and lays out the source
	if first := m.firstHitInView(); first != 0 {
		m.moveHit(first)
		return
	}
	m.revealHit()
}

// clearFind drops the query and its matches.
func (m *Model) clearFind() {
	if m.query == "" {
		return
	}
	m.query, m.cur = "", 0
	m.findFor, m.hits, m.more, m.shown = "", nil, false, nil
	m.layout(true)
}

// syncFind searches the loaded content for the query, unless it already has:
// after a reload at another revision the matches are found again.
func (m *Model) syncFind() {
	if m.query == "" || m.findFor == m.query {
		return
	}
	m.hits, m.more = find.Hits(m.lines, m.query)
	m.findFor = m.query
	if m.cur >= len(m.hits) {
		m.cur = 0
	}
}

// findActive reports whether the view shows matches.
func (m Model) findActive() bool {
	return m.query != "" && m.loaded() && m.kind == browse.Text && !m.rendered
}

// findLines are the lines the viewport shows with the matches painted: base
// shared, with the lines that have a match replaced.
func (m *Model) findLines(base []string) []string {
	shown := slices.Clone(base)
	for i := 0; i < len(m.hits); {
		l := m.hits[i].Line
		shown[l] = m.paintLine(base[l], l)
		for i < len(m.hits) && m.hits[i].Line == l {
			i++
		}
	}
	if m.pad != "" {
		shown[m.widest] = m.paintLine(base[m.widest], m.widest)
	}
	m.shown = shown
	return shown
}

// paintLine paints the matches on line l of base, adding the sideways
// scrolling pad (see pane.SidePad) when l is the widest line.
func (m *Model) paintLine(base string, l int) string {
	out := m.painter.Line(base, m.lines[l], l, m.hits, m.cur)
	if l == m.widest {
		out += m.pad
	}
	return out
}

// moveHit makes the match delta away the current one, wrapping around, and
// scrolls to it. Only the lines of the old and new match are repainted.
func (m *Model) moveHit(delta int) {
	if !m.findActive() || len(m.hits) == 0 || m.shown == nil {
		return
	}
	old := m.cur
	m.cur = (old + delta + len(m.hits)) % len(m.hits)
	base := m.base()
	// The viewport holds shown itself (SetContentLines keeps the slice it is
	// given), so repainting its lines in place is enough: painting does not
	// change a line's width, which SetContentLines would measure again over
	// the whole file.
	for _, l := range []int{m.hits[old].Line, m.hits[m.cur].Line} {
		m.shown[l] = m.paintLine(base[l], l)
	}
	m.revealHit()
}

// contentWidth is how many cells of a line the viewport shows beside its
// gutter.
func (m Model) contentWidth() int {
	vp := m.vp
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
	if !m.wrap {
		return nil
	}
	cw := m.contentWidth()
	starts := make([]int, len(m.lines))
	row := 0
	for i, l := range m.lines {
		starts[i] = row
		row += max(1, (ansi.StringWidth(l)+cw-1)/cw)
	}
	return starts
}

// hitRow is the viewport row a match starts on, which with wrapping may be a
// continuation row of its line. starts is rowStarts.
func (m Model) hitRow(h find.Hit, starts []int) int {
	if starts == nil {
		return h.Line
	}
	return starts[h.Line] + h.Col/m.contentWidth()
}

// firstHitInView is the first match at or below the top of the view, or the
// first match when there is none below.
func (m Model) firstHitInView() int {
	y, starts := m.vp.YOffset(), m.rowStarts()
	for i, h := range m.hits {
		if m.hitRow(h, starts) >= y {
			return i
		}
	}
	return 0
}

// revealHit scrolls the current match into view: to the middle of the screen
// when it is off it, and sideways when it is past either edge.
func (m *Model) revealHit() {
	if !m.findActive() || len(m.hits) == 0 {
		return
	}
	h := m.hits[m.cur]
	vp := &m.vp
	if row, y, height := m.hitRow(h, m.rowStarts()), vp.YOffset(), vp.Height(); row < y || row >= y+height {
		vp.SetYOffset(row - height/2)
	}
	if m.wrap {
		return
	}
	cw, x := m.contentWidth(), vp.XOffset()
	switch {
	case h.End <= cw:
		vp.SetXOffset(0)
	case h.Col < x || h.End > x+cw:
		vp.SetXOffset(h.Col - pane.HorizontalStep)
	}
}

// findInfo is the find's state for the path line: the input while a query is
// typed, else the query and where the current match is among them.
func (m Model) findInfo() string {
	switch {
	case m.finding:
		return m.styles.FindLabel.Render("find") + " " + m.input.View()
	case !m.findActive():
		return ""
	}
	where := "no matches"
	if len(m.hits) > 0 {
		where = fmt.Sprintf("%d/%d", m.cur+1, len(m.hits))
		if m.more {
			where += "+"
		}
	}
	query := strconv.Quote(widget.Truncate(m.query, queryWidth))
	return m.styles.FindLabel.Render("find") + " " + m.styles.FindQuery.Render(query) + m.styles.Note.Render(": "+where)
}
