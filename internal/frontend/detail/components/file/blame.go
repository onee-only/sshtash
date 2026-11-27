// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file

import (
	"context"
	"errors"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// The view can show, left of the line numbers, which commit last changed
// each line ("a" toggles it). The column names the commit on the first line
// of each run of lines it changed, and a guide marks the rest of the run
// (see blameLabel). Blame is computed in the background like the highlight:
// Work starts it once the file is loaded, and moving to another file or
// revision cancels it. Blame is the file's: it goes off when another file is
// opened, but stays on at another revision of the same file.
//
// While the column is shown, find and rendering Markdown are not offered:
// blame has to be turned off first. The arrows move a cursor over the lines
// rather than scroll, and the cursor's line always shows its commit,
// highlighted. enter (or space) asks the screen to move to that commit
// (JumpMsg), keeping the file, the cursor and blame on. d asks for that
// commit's diff, opened on the file.

const (
	// blameAuthorWidth is how many columns the author's name gets.
	blameAuthorWidth = 12
	// blameWideMin is the narrowest screen the author is shown on; below it
	// the column has only the hash and the date.
	blameWideMin = 80
)

// blameShown reports whether the view shows the blame column: blame is on
// and the file is loaded text shown as source.
func (m Model) blameShown() bool {
	return m.blame && m.loaded() && m.err == nil && m.kind == browse.Text && !m.rendered
}

// blameWant is the content whose blame should be shown, or "" for none.
func (m Model) blameWant() string {
	if !m.blameShown() {
		return ""
	}
	return m.key
}

// startBlame blames the file for want in the background.
func (m *Model) startBlame(want string) tea.Cmd {
	m.stopBlame()
	ctx, cancel := context.WithCancel(m.ctx)
	m.blameJob, m.blameStop, m.blaming = jobs.Add(1), cancel, want
	g, rev, p, job := m.git, m.rev, m.path, m.blameJob
	return func() tea.Msg {
		hunks, err := g.Blame(ctx, rev, p)
		return blamedMsg{job: job, key: want, hunks: hunks, err: err}
	}
}

// stopBlame cancels the running blame, if any.
func (m *Model) stopBlame() {
	if m.blameStop != nil {
		m.blameStop()
	}
	m.blameJob, m.blameStop, m.blaming = 0, nil, ""
}

// applyBlame shows the blame, if it is still wanted.
func (m *Model) applyBlame(msg blamedMsg) {
	if msg.key != m.blameWant() {
		return
	}
	m.stopBlame() // done; releases the context
	m.hunks, m.blameErr, m.blamed = msg.hunks, msg.err, true
	m.layout(true)
}

// toggleBlame turns the blame column on or off. Turning it on for Markdown
// shown rendered switches to the source, where the column is; on a file that
// is not text it only explains why there is nothing to show.
func (m *Model) toggleBlame() tea.Cmd {
	if !m.loaded() || m.err != nil {
		return nil
	}
	if m.kind != browse.Text {
		return notice("No blame for " + kindName(m.kind) + ".")
	}
	m.blame = !m.blame
	if m.blame {
		m.clearFind() // find and blame are exclusive
	}
	if m.blame && m.rendered {
		m.rendered = false
		m.vp.GotoTop()
	}
	m.layout(true)
	if m.blame {
		m.moveCursor(m.topLine())
	}
	return nil
}

// blameKey handles the keys that act on the blame cursor; ok is false for
// the others.
func (m Model) blameKey(msg tea.KeyPressMsg) (_ Model, _ tea.Cmd, ok bool) {
	line, page := m.line, max(m.vp.Height(), 1)
	switch msg.String() {
	case "up", "k":
		line--
	case "down", "j":
		line++
	case "pgup":
		line -= page
	case "pgdown":
		line += page
	case "ctrl+u":
		line -= max(page/2, 1)
	case "ctrl+d":
		line += max(page/2, 1)
	case "g", "home":
		line = 0
	case "G", "end":
		line = len(m.lines) - 1
	case "enter", "space":
		return m, m.openBlamed(), true
	case "d":
		if h, ok := hunkAt(m.hunks, m.line); ok {
			p := m.path
			return m, func() tea.Msg { return DiffMsg{Commit: h.Commit, Path: p} }, true
		}
		return m, nil, true
	case ":", "r":
		// Find and rendering would hide the column; it goes first.
		if msg.String() == ":" || m.markdown() {
			return m, notice("Turn blame off (a) first."), true
		}
		return m, nil, true
	default:
		return m, nil, false
	}
	m.moveCursor(line)
	return m, nil, true
}

// moveCursor puts the blame cursor on line, within the file, and scrolls it
// into view.
func (m *Model) moveCursor(line int) {
	m.line = max(min(line, len(m.lines)-1), 0)
	m.vp.LeftGutterFunc = m.gutter()
	m.revealCursor()
}

// revealCursor scrolls the view as little as it takes to show the blame
// cursor's line, all its rows when it wraps and fits.
func (m *Model) revealCursor() {
	if !m.blameShown() {
		return
	}
	vp, l := &m.vp, m.line
	start, end, total := l, l, len(m.lines)
	if starts := m.rowStarts(); starts != nil {
		total = starts[len(starts)-1] + m.lineRows(len(starts)-1)
		start = starts[l]
		end = start + m.lineRows(l) - 1
	}
	vp.SetYOffset(widget.Follow(vp.YOffset(), start, end, total, vp.Height()))
}

// lineRows is how many rows line i wraps to.
func (m Model) lineRows(i int) int {
	cw := m.contentWidth()
	return max(1, (ansi.StringWidth(m.lines[i])+cw-1)/cw)
}

// topLine is the line at the top of the view.
func (m Model) topLine() int {
	y := m.vp.YOffset()
	starts := m.rowStarts()
	if starts == nil {
		return y
	}
	return max(sort.Search(len(starts), func(i int) bool { return starts[i] > y })-1, 0)
}

// hunkAt is the hunk of hunks, in line order, that line i is in.
func hunkAt(hunks []git.BlameHunk, i int) (git.BlameHunk, bool) {
	j := sort.Search(len(hunks), func(j int) bool { return hunks[j].Start+hunks[j].Count > i })
	if j == len(hunks) || hunks[j].Start > i {
		return git.BlameHunk{}, false
	}
	return hunks[j], true
}

// openBlamed asks the screen to move to the commit that last changed the
// cursor's line, keeping the scroll position; the file stays open there
// with the cursor and blame on.
func (m Model) openBlamed() tea.Cmd {
	h, ok := hunkAt(m.hunks, m.line)
	switch {
	case !ok:
		return nil
	case h.Commit == m.rev:
		return notice("Already at " + git.ShortHash(h.Commit) + ".")
	}
	y := m.vp.YOffset()
	return func() tea.Msg { return JumpMsg{Commit: h.Commit, Offset: y} }
}

// kindName names a kind of file that is not text, for notes.
func kindName(k browse.Kind) string {
	switch k {
	case browse.Empty:
		return "an empty file"
	case browse.Binary:
		return "a binary file"
	case browse.Symlink:
		return "a symbolic link"
	case browse.Submodule:
		return "a submodule"
	}
	return "this file"
}

// blameNarrow reports whether the blame column leaves out the author.
func (m Model) blameNarrow() bool {
	return m.width < blameWideMin
}

// blameWidth is how wide the blame column is, separator included.
func blameWidth(narrow bool) int {
	w := 7 + 1 + len(text.DateLayout) // hash, date
	if !narrow {
		w += blameAuthorWidth + 1
	}
	return w + len(" │ ")
}

// blameLabel is the blame column for line i. The first line of each run of
// lines one commit last changed names the commit; the rest of the run hangs
// off it on a guide, "│" down to a "└" on its last line, so a run reads as
// one block. On the cursor's line the column names the line's commit
// wherever its run starts, highlighted. soft is a wrapped continuation row
// of the line, which only carries the guide on. hunks are in line order.
func (m Model) blameLabel(hunks []git.BlameHunk, i int, soft, narrow, cursor bool) string {
	width := blameWidth(narrow) - len(" │ ")
	rule := m.styles.LineNumber.Render(" │ ")
	h, ok := hunkAt(hunks, i)
	last := h.Start + h.Count - 1
	guide := func(mark string) string {
		return m.styles.LineNumber.Render(mark) + strings.Repeat(" ", width-1) + rule
	}
	switch {
	case cursor && !soft:
		label := ""
		if ok {
			label = git.ShortHash(h.Commit) + " "
			if !narrow {
				author := widget.Truncate(h.Author, blameAuthorWidth)
				label += author + strings.Repeat(" ", blameAuthorWidth-ansi.StringWidth(author)) + " "
			}
			label += h.When.Format(text.DateLayout)
		}
		return m.styles.BlameCursor.Render(label+strings.Repeat(" ", width-ansi.StringWidth(label))) + rule
	case !ok, soft && i == last:
		return strings.Repeat(" ", width) + rule
	case soft, i > h.Start && i < last:
		return guide("│")
	case i > h.Start:
		return guide("└")
	}
	out := m.styles.Hash.Render(git.ShortHash(h.Commit)) + " "
	if !narrow {
		author := widget.Truncate(h.Author, blameAuthorWidth)
		out += m.styles.Author.Render(author) + strings.Repeat(" ", blameAuthorWidth-ansi.StringWidth(author)) + " "
	}
	return out + m.styles.Date.Render(h.When.Format(text.DateLayout)) + rule
}

// blameInfo is the blame's state for the path line: "" once it is shown (or
// when it is off), else that it is running or why it failed.
func (m Model) blameInfo() string {
	switch {
	case !m.blameShown():
		return ""
	case !m.blamed:
		return "blaming…"
	case m.blameErr != nil:
		if errors.Is(m.blameErr, context.Canceled) {
			return ""
		}
		return "blame failed: " + m.blameErr.Error()
	}
	return ""
}
