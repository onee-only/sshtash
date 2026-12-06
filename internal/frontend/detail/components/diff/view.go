// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package diff

import (
	"fmt"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/viewport"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
)

// fileNote is what is shown in place of a file's hunks, or "" when it has
// hunks to show.
func fileNote(c git.Change, f result, l limits.Limits) string {
	switch {
	case !f.done || f.trimmed:
		return "Diffing…"
	case f.err != nil:
		return "Failed to diff:\n" + f.err.Error()
	case f.diff.TooLarge:
		return "File too large to display (" + l.TooLarge() + ")."
	case f.diff.Binary:
		return "Binary file not shown."
	case len(f.diff.Hunks) > 0:
		return ""
	case c.Status == git.ChangeRenamed:
		return "Renamed without changes."
	case c.Status == git.ChangeAdded || c.Status == git.ChangeDeleted:
		return "(empty file)"
	}
	return "No changes to the content."
}

// lines lays out a file's hunks, each led by its "@@" header, and fills in
// the gutter's line numbers. Lines are painted by prefixing the style's
// escape sequence, which is much cheaper than rendering each through
// lipgloss.
func (m *Model) lines(fd git.FileDiff) []string {
	var lines []string
	var oldNo, newNo []int
	for _, h := range fd.Hunks {
		lines = append(lines, m.hunkOpen+fmt.Sprintf("@@ -%s +%s @@", hunkRange(h.OldStart, h.OldCount), hunkRange(h.NewStart, h.NewCount))+text.SGRReset)
		oldNo, newNo = append(oldNo, 0), append(newNo, 0)
		o, n := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			line := text.ExpandTabs(strings.TrimSuffix(l.Text, "\r"))
			switch l.Op {
			case git.DiffAdd:
				n++
				lines = append(lines, m.addOpen+"+"+line+text.SGRReset)
				oldNo, newNo = append(oldNo, 0), append(newNo, n)
			case git.DiffDelete:
				o++
				lines = append(lines, m.delOpen+"-"+line+text.SGRReset)
				oldNo, newNo = append(oldNo, o), append(newNo, 0)
			default:
				o, n = o+1, n+1
				lines = append(lines, " "+line)
				oldNo, newNo = append(oldNo, o), append(newNo, n)
			}
		}
	}
	m.oldNo, m.newNo = oldNo, newNo
	return lines
}

// hunkRange is one side of a hunk header, as git writes it: the 1-based
// first line and the count, the count left out when it is 1, and the line
// before the hunk when it is empty.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return strconv.Itoa(start) + ",0"
	case 1:
		return strconv.Itoa(start + 1)
	}
	return strconv.Itoa(start+1) + "," + strconv.Itoa(count)
}

// gutter is the open file's gutter: each line's number before and after the
// commit, blank where the line is not on that side, and a rule.
func (m Model) gutter() viewport.GutterFunc {
	oldNo, newNo := m.oldNo, m.newNo
	most := 0
	for i := range oldNo {
		most = max(most, oldNo[i], newNo[i])
	}
	digits := len(strconv.Itoa(most))
	style := m.styles.LineNumber
	num := func(n int) string {
		if n == 0 {
			return strings.Repeat(" ", digits)
		}
		return fmt.Sprintf("%*d", digits, n)
	}
	return func(c viewport.GutterContext) string {
		if c.Soft || c.Index >= len(oldNo) {
			return style.Render(strings.Repeat(" ", 2*digits+1) + " │ ")
		}
		return style.Render(num(oldNo[c.Index]) + " " + num(newNo[c.Index]) + " │ ")
	}
}

// Bar is what replaces the screen's tab bar while the diff is open: what is
// compared with what, the open file below it when there is one, and a rule.
// notice, if any, is shown at the end of its last line of text.
func (m Model) Bar(notice string) string {
	rule := m.styles.Rule.Render(strings.Repeat("─", m.width))
	var tail string
	if notice != "" {
		tail = "  " + m.styles.Note.Render(notice)
	}
	if !m.fileOpen() {
		return m.compareLine(tail) + "\n" + rule
	}
	return m.compareLine("") + "\n" + m.fileLine(tail) + "\n" + rule
}

// BarHeight is how many lines Bar renders, without rendering it: the
// compare line and the rule, with the open file's line between them.
func (m Model) BarHeight() int {
	if !m.fileOpen() {
		return 2
	}
	return 3
}

// fileOpen reports whether a file's diff is open, not the list of files.
func (m Model) fileOpen() bool {
	return m.open && m.cursor < len(m.changes)
}

// compareLine is the bar's first line: the commit compared from, an arrow,
// and the commit compared to, then for a comparison how many files changed,
// and tail.
//
// The commit compared from is the commit's parent ("empty tree" for a root
// commit), or the base it is compared against: the base's merge base with
// the commit when compared that way. The commit compared to goes by the name
// of the ref it is the tip of, if any.
func (m Model) compareLine(tail string) string {
	st := m.styles
	listed := m.listed && m.err == nil
	if m.title != "" {
		line := st.Subject.Render(m.title)
		if listed {
			files := fmt.Sprintf("%d files", len(m.changes))
			if len(m.changes) == 1 {
				files = "1 file"
			}
			line += st.Note.Render("  " + files)
		}
		return line + tail
	}
	side := func(name, hash string) string {
		switch {
		case hash == "":
			return st.Subject.Render(name)
		case name == "":
			return st.Hash.Render(git.ShortHash(hash))
		}
		return st.Subject.Render(name) + " " + st.Hash.Render(git.ShortHash(hash))
	}

	var from string
	switch {
	case m.base.Full == "" && !listed:
		from = st.Note.Render("parent")
	case m.base.Full == "" && m.cmp.Base == "":
		from = st.Note.Render("empty tree")
	case m.base.Full == "":
		from = st.Note.Render("parent ") + side("", m.cmp.Base)
	case !listed:
		from = side(m.base.Name, "")
	case m.cmp.MergeBase && !m.cmp.Linear:
		from = st.Note.Render("merge base ") + side("", m.cmp.Base) + st.Note.Render(" of ") + side(m.base.Name, "")
	case m.base.Kind == git.RefCommit: // its name is its hash
		from = side("", m.cmp.Base)
	default:
		from = side(m.base.Name, m.cmp.Base)
	}
	line := from + st.Note.Render(" → ") + side(m.tipOf, m.commit)

	if m.base.Full != "" && listed {
		files := fmt.Sprintf("%d files", len(m.changes))
		if len(m.changes) == 1 {
			files = "1 file"
		}
		if m.cmp.Unrelated {
			files = "no common history · " + files
		}
		line += st.Note.Render("  " + files)
	}
	return line + tail
}

// fileLine is the bar's line for the open file: its path, status, counts and
// place among the files, then tail.
func (m Model) fileLine(tail string) string {
	c := m.changes[m.cursor]
	info := "  " + m.statusLetter(c.Status) + "  " + m.stat(m.files[m.cursor]) +
		m.styles.Note.Render(fmt.Sprintf("  %d/%d", m.cursor+1, len(m.changes)))
	room := m.width - ansi.StringWidth(info) - ansi.StringWidth(tail)
	return m.styles.Path.Render(text.TruncateLeft(label(c), max(room, text.MinPathWidth))) + info + tail
}

// label names a change: its path, or both paths for a rename.
func label(c git.Change) string {
	if c.Status == git.ChangeRenamed {
		return c.From + " → " + c.To
	}
	return c.Path()
}

// statusLetter is a change's status, colored.
func (m Model) statusLetter(s git.ChangeStatus) string {
	switch s {
	case git.ChangeAdded:
		return m.styles.Add.Render(s.Letter())
	case git.ChangeDeleted:
		return m.styles.Delete.Render(s.Letter())
	case git.ChangeRenamed:
		return m.styles.Renamed.Render(s.Letter())
	}
	return m.styles.Hash.Render(s.Letter())
}

// stat is a change's line counts, or what stands in for them.
func (m Model) stat(f result) string {
	switch {
	case !f.done:
		return m.styles.Note.Render("…")
	case f.err != nil:
		return m.styles.Note.Render("failed")
	case f.diff.Binary:
		return m.styles.Note.Render("binary")
	case f.diff.TooLarge:
		return m.styles.Note.Render("too large")
	}
	var parts []string
	if f.diff.Added > 0 || f.diff.Deleted == 0 {
		parts = append(parts, m.styles.Add.Render("+"+strconv.Itoa(f.diff.Added)))
	}
	if f.diff.Deleted > 0 {
		parts = append(parts, m.styles.Delete.Render("−"+strconv.Itoa(f.diff.Deleted)))
	}
	return strings.Join(parts, " ")
}

// View renders the content area: the list, or the open file, exactly as
// tall as the size set.
func (m Model) View() string {
	switch {
	case !m.listed:
		return text.Fit(m.styles.Note.Render("Loading…"), m.height)
	case m.err != nil:
		return text.Fit(m.styles.Note.Render("Failed to list changes:\n"+m.err.Error()), m.height)
	case len(m.changes) == 0:
		return text.Fit(m.styles.Note.Render("(no changes)"), m.height)
	case m.open:
		return text.Fit(m.vp.View(), m.height)
	}
	start := max(min(m.scroll, len(m.changes)), 0)
	end := min(start+m.height, len(m.changes))
	rows := make([]string, 0, m.height)
	for i := start; i < end; i++ {
		rows = append(rows, m.row(i))
	}
	return strings.Join(text.Window(rows, 0, m.height), "\n")
}

// row renders one row of the list: a cursor marker, the status, the path
// (cut from the left when it is long) and, at the right edge, the line
// counts.
func (m Model) row(i int) string {
	marker := "  "
	if i == m.cursor {
		marker = m.styles.Cursor.Render("> ")
	}
	c := m.changes[i]
	stat := m.stat(m.files[i])
	room := m.width - 2 - 3 - 2 - ansi.StringWidth(stat)
	left := marker + m.statusLetter(c.Status) + "  " + m.styles.File.Render(text.TruncateLeft(label(c), max(room, text.MinPathWidth)))
	gap := max(m.width-ansi.StringWidth(left)-ansi.StringWidth(stat), 2)
	return left + strings.Repeat(" ", gap) + stat
}

// Hints are the key hints while the diff is open.
func (m Model) Hints() []keyhint.Binding {
	if m.open {
		hints := []keyhint.Binding{keyhint.Bind("↑/↓", "scroll")}
		if !m.wrap {
			hints = append(hints, keyhint.Bind("←/→", "pan").Dropped(3))
		}
		desc := "wrap"
		if m.wrap {
			desc = "no wrap"
		}
		return append(hints,
			keyhint.Bind("n/N", "next/prev file").Dropped(1),
			keyhint.Bind("w", desc).Dropped(2),
			keyhint.Bind("esc/q", "files"))
	}
	var hints []keyhint.Binding
	if m.listed && len(m.changes) > 0 {
		hints = append(hints, keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "diff"))
	}
	switch {
	case m.title != "":
		return append(hints, keyhint.Bind("esc/q", "close"))
	case m.base.Full == "":
		return append(hints, keyhint.Bind("b", "compare").Dropped(2), keyhint.Bind("esc/q", "close"))
	}
	hints = append(hints, keyhint.Bind("b", "base").Dropped(2))
	if m.dotsMatter() {
		desc := "direct"
		if m.twoDot {
			desc = "from merge base"
		}
		hints = append(hints, keyhint.Bind(".", desc).Dropped(2))
	}
	return append(hints, keyhint.Bind("esc/q", "commit"))
}
