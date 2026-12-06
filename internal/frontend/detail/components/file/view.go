// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file

import (
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/viewport"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
)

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

// errText explains why a file could not be loaded, within l.
func errText(err error, l limits.Limits) string {
	if errors.Is(err, git.ErrTooLarge) {
		return "File too large to display (" + l.TooLarge() + ")."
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
