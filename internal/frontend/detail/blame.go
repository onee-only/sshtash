// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"sort"
	"strings"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/util/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// The file view can show, left of the line numbers, which commit last changed
// each line ("a" toggles it). The column names the commit on the first line
// of each run of lines it changed, and a guide marks the rest of the run
// (see blameLabel). Blame is computed
// in the background like the highlight: renderCmds starts it once the file
// is loaded, and moving to another file, revision or screen cancels it.
// Blame is the file's: it goes off when another file is opened, but stays on
// at another revision of the same file.
//
// While the column is shown, find and rendering Markdown are not offered:
// blame has to be turned off first.

const (
	// blameAuthorWidth is how many columns the author's name gets.
	blameAuthorWidth = 12
	// blameWideMin is the narrowest screen the author is shown on; below it
	// the column has only the hash and the date.
	blameWideMin = 80
)

// fileBlamedMsg carries the blame of the open file.
type fileBlamedMsg struct {
	id    uint64
	key   string // the file (codeKey) the blame is for
	hunks []git.BlameHunk
	err   error
}

// blameShown reports whether the open file shows the blame column: blame is
// on and the file is loaded text shown as source.
func (m Model) blameShown() bool {
	return m.file.blame && m.fileLoaded() && m.file.err == nil && m.file.kind == fileText && !m.file.rendered
}

// blameWant is the file whose blame should be shown, or "" for none.
func (m Model) blameWant() string {
	if !m.blameShown() {
		return ""
	}
	return m.file.key
}

// blameCmd blames the open file in the background, cancelling any blame still
// running.
func (m *Model) blameCmd() tea.Cmd {
	m.stopBlame()
	want := m.blameWant()
	if want == "" {
		return nil
	}
	id := track(&m.req.rev.blame)
	g, rev, p := m.git, m.rev, m.file.path
	ctx, cancel := context.WithCancel(context.Background())
	m.blameStop, m.blaming = cancel, want
	return func() tea.Msg {
		hunks, err := g.Blame(ctx, rev, p)
		return fileBlamedMsg{id: id, key: want, hunks: hunks, err: err}
	}
}

// stopBlame cancels the blame running for the open file, if any.
func (m *Model) stopBlame() {
	if m.blameStop != nil {
		m.blameStop()
	}
	m.blameStop, m.blaming = nil, ""
	m.req.rev.blame = 0
}

// applyBlame shows the blame of the open file, if it is still wanted.
func (m *Model) applyBlame(msg fileBlamedMsg) {
	if msg.key != m.blameWant() {
		return
	}
	m.stopBlame() // done; releases the context
	m.file.hunks, m.file.blameErr, m.file.blamed = msg.hunks, msg.err, true
	m.layoutFile(true)
}

// toggleBlame turns the blame column on or off. Turning it on for Markdown
// shown rendered switches to the source, where the column is; on a file that
// is not text it only explains why there is nothing to show.
func (m *Model) toggleBlame() {
	if !m.fileLoaded() || m.file.err != nil {
		return
	}
	if m.file.kind != fileText {
		m.fileNotice = "No blame for " + kindName(m.file.kind) + "."
		return
	}
	m.file.blame = !m.file.blame
	if m.file.blame {
		m.clearFind() // find and blame are exclusive
	}
	if m.file.blame && m.file.rendered {
		m.file.rendered = false
		m.fileVP.GotoTop()
	}
	m.layoutFile(true)
}

// kindName names a kind of file that is not text, for notes.
func kindName(k fileKind) string {
	switch k {
	case fileEmpty:
		return "an empty file"
	case fileBinary:
		return "a binary file"
	case fileSymlink:
		return "a symbolic link"
	case fileSubmodule:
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
	w := 7 + 1 + len(dateLayout) // hash, date
	if !narrow {
		w += blameAuthorWidth + 1
	}
	return w + len(" │ ")
}

// blameLabel is the blame column for line i of the open file. The first line
// of each run of lines one commit last changed names the commit; the rest of
// the run hangs off it on a guide, "│" down to a "└" on its last line, so a
// run reads as one block. soft is a wrapped continuation row of the line,
// which only carries the guide on. hunks are in line order.
func (m Model) blameLabel(hunks []git.BlameHunk, i int, soft, narrow bool) string {
	width := blameWidth(narrow) - len(" │ ")
	rule := m.styles.lineNumber.Render(" │ ")
	h, ok := hunkAt(hunks, i)
	last := h.Start + h.Count - 1
	guide := func(mark string) string {
		return m.styles.lineNumber.Render(mark) + strings.Repeat(" ", width-1) + rule
	}
	switch {
	case !ok, soft && i == last:
		return strings.Repeat(" ", width) + rule
	case soft, i > h.Start && i < last:
		return guide("│")
	case i > h.Start:
		return guide("└")
	}
	out := m.styles.hash.Render(git.ShortHash(h.Commit)) + " "
	if !narrow {
		author := widget.Truncate(h.Author, blameAuthorWidth)
		out += m.styles.entryFile.Render(author) + strings.Repeat(" ", blameAuthorWidth-ansi.StringWidth(author)) + " "
	}
	return out + m.styles.entryDate.Render(h.When.Format(dateLayout)) + rule
}

// hunkAt is the hunk of hunks, in line order, that line i is in.
func hunkAt(hunks []git.BlameHunk, i int) (git.BlameHunk, bool) {
	j := sort.Search(len(hunks), func(j int) bool { return hunks[j].Start+hunks[j].Count > i })
	if j == len(hunks) || hunks[j].Start > i {
		return git.BlameHunk{}, false
	}
	return hunks[j], true
}

// blameInfo is the blame's state for the path line: "" once it is shown (or
// when it is off), else that it is running or why it failed.
func (m Model) blameInfo() string {
	switch {
	case !m.blameShown():
		return ""
	case !m.file.blamed:
		return "blaming…"
	case m.file.blameErr != nil:
		if errors.Is(m.file.blameErr, context.Canceled) {
			return ""
		}
		return "blame failed: " + m.file.blameErr.Error()
	}
	return ""
}
