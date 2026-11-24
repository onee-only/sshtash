// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/git"
)

// View renders the whole screen at its full size: the header, control row and
// tab bar on top, the active tab (or the ref picker when open) in the middle,
// and the key hints at the bottom.
func (m Model) View() string {
	top := m.topView()
	footer := m.footerView()

	ch := m.contentH
	if ch < 1 {
		ch = 1
	}
	content := m.contentView(ch)

	return lipgloss.JoinVertical(lipgloss.Left, top, "", content, "", footer)
}

// topView stacks the header, control row and tab bar. It is also measured by
// layout to size the content region, so it must not depend on content state.
func (m Model) topView() string {
	return lipgloss.JoinVertical(
		lipgloss.Left,
		m.headerView(),
		"",
		m.controlRow(),
		"",
		m.tabBar(),
	)
}

// headerView is the repository name and its full description, wrapped to the
// screen width.
func (m Model) headerView() string {
	name := m.styles.name.Render(m.repo.Name)
	if strings.TrimSpace(m.repo.Description) == "" {
		return name
	}
	desc := m.styles.desc.Width(m.maxWidth()).Render(m.repo.Description)
	return lipgloss.JoinVertical(lipgloss.Left, name, "", desc)
}

// controlRow is the revision picker on the left and the revision's tip commit
// next to it. The clone address is copied with a key binding, so there is no
// Copy button here.
func (m Model) controlRow() string {
	left := m.styles.refButton.Render(m.ref)
	if tip := m.tipView(); tip != "" {
		return left + "  " + tip
	}
	return left
}

// tipView is the short hash and subject of the revision's tip commit, or a
// status note while it loads or if it failed.
func (m Model) tipView() string {
	if m.tipErr != nil {
		return m.styles.dim.Render("(unresolved)")
	}
	if m.tipCommit == nil {
		return m.styles.dim.Render("…")
	}
	hash := m.styles.hash.Render(shortHash(m.tipCommit.Hash))
	return hash + " " + m.styles.subject.Render(m.tipCommit.Subject)
}

// tabBar is the horizontal tab selector with an underline rule beneath it. Only
// the visible tabs are drawn (README is dropped when the revision has none).
func (m Model) tabBar() string {
	tabs := m.visibleTabs()
	labels := make([]string, len(tabs))
	for i, t := range tabs {
		if t == m.tab {
			labels[i] = m.styles.tabActive.Render(t.label())
		} else {
			labels[i] = m.styles.tabInactive.Render(t.label())
		}
	}
	bar := lipgloss.JoinHorizontal(lipgloss.Bottom, labels...)
	rule := m.styles.tabRule.Render(strings.Repeat("─", m.maxWidth()))
	return lipgloss.JoinVertical(lipgloss.Left, bar, rule)
}

// contentView renders the active tab's body (or the ref picker when open),
// fitted to height lines.
func (m Model) contentView(height int) string {
	if m.pickerOpen {
		return fitHeight(m.picker.view(m.styles), height)
	}
	switch m.tab {
	case tabCode:
		return m.codeView(height)
	case tabHistory:
		return m.historyView(height)
	default:
		return fitHeight(m.readme.View(), height)
	}
}

// codeView renders the file browser: a path breadcrumb and the directory
// listing, windowed around the cursor.
func (m Model) codeView(height int) string {
	if m.codeErr != nil {
		return fitHeight(m.styles.dim.Render("Failed to load tree:\n"+m.codeErr.Error()), height)
	}

	crumb := m.styles.dim.Render("/" + m.codePath)
	listH := height - 1
	if listH < 1 {
		listH = 1
	}

	if len(m.codeEntries) == 0 {
		body := fitHeight(m.styles.dim.Render("(empty)"), listH)
		return lipgloss.JoinVertical(lipgloss.Left, crumb, body)
	}

	rows := make([]string, len(m.codeEntries))
	for i, e := range m.codeEntries {
		rows[i] = m.entryRow(e, i == m.codeCursor)
	}
	body := strings.Join(window(rows, m.codeCursor, listH), "\n")
	return lipgloss.JoinVertical(lipgloss.Left, crumb, body)
}

// entryRow renders one Code listing row: a cursor marker, the name (directories
// styled and suffixed with "/"), and the size for files.
func (m Model) entryRow(e git.TreeEntry, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.cursor.Render("> ")
	}

	if e.Kind == git.EntryDir {
		return marker + m.styles.entryDir.Render(e.Name+"/")
	}

	name := m.styles.entryFile.Render(e.Name)
	size := m.styles.entrySize.Render(fmtSize(e.Size))
	gap := m.maxWidth() - lipgloss.Width(marker) - lipgloss.Width(name) - lipgloss.Width(size)
	if gap < 1 {
		return marker + name
	}
	return marker + name + strings.Repeat(" ", gap) + size
}

// historyView renders the commit log, windowed around the cursor.
func (m Model) historyView(height int) string {
	if m.histErr != nil {
		return fitHeight(m.styles.dim.Render("Failed to load history:\n"+m.histErr.Error()), height)
	}
	if len(m.commits) == 0 {
		return fitHeight(m.styles.dim.Render("(no commits)"), height)
	}

	// A multi-page history reserves the bottom line for a page indicator.
	status := m.historyStatus()
	listH := height
	if status != "" {
		listH = height - 1
		if listH < 1 {
			listH = 1
		}
	}

	// Each commit is one row. A commit with a message body shows a dim "…"
	// marker at the right while collapsed; the commit under the cursor drops
	// the marker and expands its full body below instead, fenced by a blank
	// line above and below. cursorLine tracks the active commit's row so the
	// window scrolls to keep it (and its expanded body) in view.
	var lines []string
	cursorLine := 0
	for i, c := range m.commits {
		active := i == m.histCursor
		if active {
			cursorLine = len(lines)
		}
		lines = append(lines, m.commitRow(c, active))
		if active {
			if body := m.commitBody(c); len(body) > 0 {
				lines = append(lines, "")
				lines = append(lines, body...)
				lines = append(lines, "")
			}
		}
	}
	body := strings.Join(window(lines, cursorLine, listH), "\n")
	if status == "" {
		return body
	}
	return lipgloss.JoinVertical(lipgloss.Left, body, status)
}

// historyStatus is a one-line page indicator shown under the commit list when
// the history spans more than one page. It is empty on a single-page history.
func (m Model) historyStatus() string {
	if m.histPage == 0 && m.histNextStart == "" {
		return ""
	}
	return m.styles.dim.Render(fmt.Sprintf("page %d", m.histPage+1))
}

// commitRow renders one History row: a cursor marker, short hash, date and
// subject. A collapsed commit that has a message body gets a dim "…" marker
// right after the subject; the active commit omits it (its body is expanded
// below instead).
func (m Model) commitRow(c git.Commit, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.cursor.Render("> ")
	}
	hash := m.styles.hash.Render(shortHash(c.Hash))
	date := m.styles.entrySize.Render(c.When.When.Format("2006-01-02"))
	subject := m.styles.subject.Render(c.Subject)
	if !active && hasBody(c) {
		subject += " " + m.styles.commitMore.Render("…")
	}
	return marker + hash + " " + date + "  " + subject
}

// commitBody renders a commit's message body as indented, dimmed lines, or nil
// when the message is a single line. The lines are wrapped to the content width
// so long paragraphs do not overflow.
func (m Model) commitBody(c git.Commit) []string {
	if !hasBody(c) {
		return nil
	}
	const indent = "      " // aligns under the subject, past "> " + hash
	width := m.maxWidth() - len(indent)
	if width < 1 {
		width = 1
	}
	wrapped := m.styles.commitBody.Width(width).Render(c.Body)
	raw := strings.Split(wrapped, "\n")
	out := make([]string, len(raw))
	for i, l := range raw {
		out[i] = indent + l
	}
	return out
}

// hasBody reports whether a commit's message has more than its subject line.
func hasBody(c git.Commit) bool {
	return strings.TrimSpace(c.Body) != ""
}

// footerView is the one-line key hint, tailored to whether the picker is open.
func (m Model) footerView() string {
	var hints []string
	if m.pickerOpen {
		hints = []string{"↑/↓ move", "enter select", "esc cancel"}
	} else {
		hints = []string{"tab switch", "b branch/tag"}
		if m.tab == tabHistory && (m.histPage > 0 || m.histNextStart != "") {
			hints = append(hints, "←/→ h/l page")
		}
		hints = append(hints, "c copy remote", "esc back")
	}
	return m.styles.footer.Render(strings.Join(hints, " • "))
}

// maxWidth is the usable content width (never below 1).
func (m Model) maxWidth() int {
	if m.width < 1 {
		return 1
	}
	return m.width
}

// window returns exactly height lines from lines, scrolled so cursor stays
// visible, padding with blank lines when there are fewer than height.
func window(lines []string, cursor, height int) []string {
	if height < 1 {
		height = 1
	}
	start := 0
	if cursor >= height {
		start = cursor - height + 1
	}
	end := start + height
	if end > len(lines) {
		end = len(lines)
	}
	out := make([]string, 0, height)
	out = append(out, lines[start:end]...)
	for len(out) < height {
		out = append(out, "")
	}
	return out
}

// fitHeight pads or truncates s to exactly height lines.
func fitHeight(s string, height int) string {
	if height < 1 {
		height = 1
	}
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
