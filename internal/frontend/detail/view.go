// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/git"
)

// dateLayout is how commit dates are shown in the History tab.
const dateLayout = "2006-01-02"

// View renders the whole screen at its full size: the header, control row and
// tab bar on top, the active tab (or the ref picker when open) in the middle,
// and the key hints at the bottom. Every line is clipped to the screen width.
func (m Model) View() string {
	var out string
	if m.uninitialized() {
		out = m.uninitializedView()
	} else {
		out = lipgloss.JoinVertical(lipgloss.Left,
			m.topView(), "", m.contentView(max(m.contentH, 1)), "", m.footerView())
	}
	lines := strings.Split(out, "\n")
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, m.maxWidth(), "")
	}
	return strings.Join(lines, "\n")
}

// uninitializedView replaces everything below the description (the control
// row, tabs and content) with a notice, for a repository with no commits and
// no refs.
func (m Model) uninitializedView() string {
	header := m.headerView()
	footer := m.footerView()
	h := max(m.height-lipgloss.Height(header)-lipgloss.Height(footer)-2, 1)
	note := m.styles.dim.Render("This repository is not initialized.")
	return lipgloss.JoinVertical(lipgloss.Left, header, "", fitHeight(note, h), "", footer)
}

// topView stacks the header, control row and tab bar.
func (m Model) topView() string {
	return lipgloss.JoinVertical(
		lipgloss.Left,
		m.headerView(),
		"",
		m.controlRow(),
		"",
		m.tabBarOrFile(),
	)
}

// tabBarOrFile is the tab bar, or the open file's path in its place.
func (m Model) tabBarOrFile() string {
	if m.file.path != "" {
		return m.fileBar()
	}
	return m.tabBar()
}

// headerView is the repository name and its full description, wrapped to the
// screen width.
func (m Model) headerView() string {
	name := m.styles.name.Render(m.repo.Name)
	desc := strings.TrimSpace(m.repo.Description)
	if desc == "" {
		return name
	}
	return lipgloss.JoinVertical(lipgloss.Left, name, "", m.styles.desc.Width(m.maxWidth()).Render(desc))
}

// controlRow is the selected revision and its tip commit's subject. The
// revision is its name followed by a muted note of what it is: "(branch ->
// hash)" or "(tag -> hash)" with the commit it is pinned to, or "(commit)"
// for a single commit, whose name already is its hash. The clone address is
// copied with a key binding, so there is no Copy button here.
func (m Model) controlRow() string {
	if m.ref.Full == "" {
		return m.styles.dim.Render("…")
	}
	left := m.styles.refButton.Render(m.ref.Name) + " " + m.styles.dim.Render(m.refNote())

	switch {
	case m.tipErr != nil:
		return left + "  " + m.styles.dim.Render("(unresolved)")
	case m.tipCommit == nil:
		return left
	}
	room := m.maxWidth() - lipgloss.Width(left) - 2
	return left + "  " + m.styles.subject.Render(truncate(m.tipCommit.Subject, room))
}

// refNote is the parenthesised kind of the selected ref shown after its name,
// with the commit a branch or tag is pinned to ("…" while it resolves).
func (m Model) refNote() string {
	kind := "branch"
	switch m.ref.Kind {
	case git.RefCommit:
		return "(commit)"
	case git.RefTag:
		kind = "tag"
	}
	hash := "…"
	if m.rev != "" {
		hash = shortHash(m.rev)
	}
	return "(" + kind + " -> " + hash + ")"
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

// contentView renders the active tab's body (or the ref picker when open, or
// a status note while the repository or revision is not ready), fitted to
// height lines.
func (m Model) contentView(height int) string {
	if note, ok := m.screenStatus(); ok {
		return fitHeight(note, height)
	}
	if m.pickerOpen {
		return fitHeight(m.pickerView(), height)
	}
	if m.file.path != "" {
		return m.fileView(height)
	}
	switch m.tab {
	case tabCode:
		return m.codeView(height)
	case tabHistory:
		return m.historyView(height)
	default:
		if m.readmeRev != m.rev {
			return fitHeight(m.styles.dim.Render("Loading…"), height)
		}
		return fitHeight(m.readme.View(), height)
	}
}

// screenStatus is the note shown in place of every tab while there is no
// revision to browse: the repository is opening or failed to open, it has no
// commits, or the selected ref is being (or failed to be) resolved.
func (m Model) screenStatus() (string, bool) {
	switch {
	case m.openErr != nil:
		return m.styles.dim.Render("Failed to open repository:\n" + m.openErr.Error()), true
	case m.git == nil:
		return m.styles.dim.Render("Opening repository…"), true
	case m.pickerOpen:
		return "", false // the picker works without a pinned revision
	case m.ref.Full == "" && m.headErr != nil:
		return m.styles.dim.Render("Failed to read HEAD:\n" + m.headErr.Error()), true
	case m.ref.Full == "" && m.noHead && m.refsLoaded && m.refsErr != nil:
		return m.styles.dim.Render("Failed to list refs:\n" + m.refsErr.Error()), true
	case m.tipErr != nil:
		return m.styles.dim.Render("Failed to resolve " + m.ref.Name + ":\n" + m.tipErr.Error()), true
	case m.rev == "":
		return m.styles.dim.Render("Loading…"), true
	}
	return "", false
}

// pickerView renders the ref dropdown, windowed to the content height, with
// the commit hash box floating to its right while it is open. The box being
// typed into has the highlighted border.
func (m Model) pickerView() string {
	refs := m.styles.picker
	if m.hashTyping {
		refs = m.styles.pickerBlurred
	}
	box := refs.Render(strings.Join(m.pickerRefLines(), "\n"))
	if !m.hashTyping {
		return box
	}
	hash := m.styles.picker.Render(strings.Join(m.hashBoxLines(), "\n"))
	return lipgloss.JoinHorizontal(lipgloss.Top, box, " ", hash)
}

// pickerRefLines is the ref list (or its loading, empty or error note) inside
// the picker's border.
func (m Model) pickerRefLines() []string {
	var body []string
	switch {
	case !m.refsLoaded:
		body = []string{m.styles.dim.Render("loading branches and tags…")}
	case m.picker.empty() && m.refsErr != nil:
		body = []string{m.styles.dim.Render("Failed to list refs:\n" + m.refsErr.Error())}
	case m.picker.empty():
		body = []string{m.styles.dim.Render("no branches or tags")}
	default:
		lines, _ := m.picker.lines(m.styles)
		body = window(lines, m.pickerScroll, min(m.pickerListHeight(), len(lines)))
		if m.refsErr != nil {
			body = append(body, m.styles.dim.Render("(some refs failed to load)"))
		}
	}
	return body
}

// hashBoxLines is the commit hash box beside the ref list: its title, the
// input below it, and the lookup's status or error when there is one.
func (m Model) hashBoxLines() []string {
	lines := []string{m.styles.pickerHeader.Render("Commit"), m.hashInput.View()}
	switch {
	case m.hashResolving:
		lines = append(lines, m.styles.dim.Render("resolving…"))
	case m.hashErr != nil:
		lines = append(lines, m.styles.dim.Render(hashErrText(m.hashErr)))
	}
	return lines
}

// hashErrText explains why a typed commit hash was not accepted.
func hashErrText(err error) string {
	switch {
	case errors.Is(err, git.ErrBadPrefix):
		return fmt.Sprintf("not a commit hash (%d–40 hex digits)", git.MinPrefixLen)
	case errors.Is(err, git.ErrAmbiguous):
		return "ambiguous; type more digits"
	case errors.Is(err, git.ErrResolve):
		return "no commit matches"
	}
	return "lookup failed: " + err.Error()
}

// pickerListHeight is how many ref rows fit inside the picker's border.
func (m Model) pickerListHeight() int {
	return max(m.contentH-2, 1)
}

// codeView renders the file browser: a path breadcrumb and the directory
// listing, windowed to keep the cursor in view.
func (m Model) codeView(height int) string {
	if m.codeKey != codeKey(m.rev, m.codePath) {
		return fitHeight(m.styles.dim.Render("Loading…"), height)
	}
	if m.codeErr != nil {
		return fitHeight(m.styles.dim.Render("Failed to load tree:\n"+m.codeErr.Error()), height)
	}

	crumb := m.styles.dim.Render("/" + m.codePath)
	if m.codeMissing != "" {
		crumb += m.styles.dim.Render("  · " + m.missingNote())
	}
	listH := m.codeListHeight()

	lines, _, _ := m.codeLines()
	if lines == nil {
		return lipgloss.JoinVertical(lipgloss.Left, crumb, fitHeight(m.styles.dim.Render("(empty)"), listH))
	}
	return lipgloss.JoinVertical(lipgloss.Left, crumb, strings.Join(window(lines, m.codeScroll, listH), "\n"))
}

// missingNote says which path the revision lacks, relative to the directory
// shown in its place.
func (m Model) missingNote() string {
	rel := m.codeMissing
	if m.codePath != "" {
		rel = strings.TrimPrefix(rel, m.codePath+"/")
	}
	return rel + " not found at " + shortHash(m.rev)
}

// codeListHeight is how many listing rows fit under the breadcrumb.
func (m Model) codeListHeight() int {
	return max(m.contentH-1, 1)
}

// codeLines renders every listing row, returning the rows and the cursor's
// line (as a start..end span for follow). It returns nil when there is no
// loaded, non-empty listing for the pinned revision.
func (m Model) codeLines() (lines []string, start, end int) {
	if m.codeKey != codeKey(m.rev, m.codePath) || m.codeErr != nil || len(m.codeEntries) == 0 {
		return nil, 0, 0
	}
	lines = make([]string, len(m.codeEntries))
	for i, e := range m.codeEntries {
		lines[i] = m.entryRow(e, i == m.codeCursor)
	}
	return lines, m.codeCursor, m.codeCursor
}

// entryRow renders one Code listing row: a cursor marker and the name, with
// directories styled and suffixed with "/".
func (m Model) entryRow(e git.TreeEntry, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.cursor.Render("> ")
	}
	label := e.Name
	style := m.styles.entryFile
	if e.Kind == git.EntryDir {
		label += "/"
		style = m.styles.entryDir
	}
	return marker + style.Render(truncate(label, m.maxWidth()-2))
}

// historyView renders the commit log, windowed to keep the active commit and
// its expanded body in view.
func (m Model) historyView(height int) string {
	switch {
	case m.histRev != m.rev:
		return fitHeight(m.styles.dim.Render("Loading…"), height)
	case m.histErr != nil:
		return fitHeight(m.styles.dim.Render("Failed to load history:\n"+m.histErr.Error()), height)
	case len(m.commits) == 0:
		return fitHeight(m.styles.dim.Render("(no commits)"), height)
	}

	lines, _, _ := m.historyLines()
	body := strings.Join(window(lines, m.histScroll, m.historyListHeight()), "\n")
	if !m.multiPage() {
		return body
	}
	// A multi-page history reserves a blank line and the page indicator
	// below the list.
	return lipgloss.JoinVertical(lipgloss.Left, body, "", m.pageIndicator())
}

// pageIndicator is "< p.N >", each arrow bright when there is a page that
// way and dim when there is not.
func (m Model) pageIndicator() string {
	arrow := func(s string, ok bool) string {
		if ok {
			return m.styles.pageActive.Render(s)
		}
		return m.styles.pageDisabled.Render(s)
	}
	return arrow("<", m.histPage > 0) + " " +
		m.styles.dim.Render(fmt.Sprintf("p.%d", m.histPage+1)) + " " +
		arrow(">", m.histHasNext)
}

// historyListHeight is how many commit lines fit above the page indicator.
func (m Model) historyListHeight() int {
	if m.multiPage() {
		return max(m.contentH-2, 1)
	}
	return max(m.contentH, 1)
}

// historyLines renders the loaded page: one row per commit, with the active
// commit's body expanded below its row, fenced by a blank line above and
// below. start..end spans the active commit's row and body, which follow keeps
// in view. It returns nil when no page is loaded for the pinned revision.
func (m Model) historyLines() (lines []string, start, end int) {
	if m.histRev != m.rev || m.histErr != nil || len(m.commits) == 0 {
		return nil, 0, 0
	}
	for i, c := range m.commits {
		active := i == m.histCursor
		if active {
			start = len(lines)
		}
		lines = append(lines, m.commitRow(c, active))
		if active {
			if body := m.commitBody(c); len(body) > 0 {
				lines = append(lines, "")
				lines = append(lines, body...)
				lines = append(lines, "")
			}
			end = len(lines) - 1
		}
	}
	return lines, start, end
}

// commitRow renders one History row: a cursor marker, short hash and subject,
// with the date at the right edge. A collapsed commit that has a message body
// gets a dim "…" marker right after the subject; the active commit omits it
// (its body is expanded below instead).
func (m Model) commitRow(c git.Commit, active bool) string {
	marker := "  "
	if active {
		marker = m.styles.cursor.Render("> ")
	}
	hash := shortHash(c.Hash)
	date := c.Committer.When.Format(dateLayout)

	more := !active && hasBody(c)
	// The subject gets what is left after the hash and the date, keeping
	// at least two columns before the date.
	room := m.maxWidth() - (2 + len(hash) + 1) - (2 + len(date))
	if more {
		room -= 2 // " …"
	}
	left := marker + m.styles.hash.Render(hash) + " " + m.styles.subject.Render(truncate(c.Subject, room))
	if more {
		left += " " + m.styles.commitMore.Render("…")
	}
	gap := max(m.maxWidth()-lipgloss.Width(left)-len(date), 2)
	return left + strings.Repeat(" ", gap) + m.styles.entryDate.Render(date)
}

// commitBody renders a commit's message body as indented, dimmed lines, or nil
// when the message is a single line. The lines are wrapped to the content width
// so long paragraphs do not overflow.
func (m Model) commitBody(c git.Commit) []string {
	if !hasBody(c) {
		return nil
	}
	const indent = "      " // aligns under the subject, past "> " + hash
	width := max(m.maxWidth()-len(indent), 1)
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

// footerView is the one-line key hint, tailored to the screen's state.
func (m Model) footerView() string {
	var hints []keyhint.Binding
	switch {
	case m.pickerOpen && m.hashTyping:
		hints = []keyhint.Binding{keyhint.Bind("enter", "go"), keyhint.Bind("esc", "cancel")}
	case m.pickerOpen:
		hints = []keyhint.Binding{keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "select"), keyhint.Bind(":", "commit"), keyhint.Bind("esc", "cancel")}
	case m.git == nil:
		hints = []keyhint.Binding{keyhint.Bind("esc", "back")}
	case m.file.path != "":
		hints = m.fileHints()
	case m.uninitialized():
		if m.remoteAddr != "" {
			hints = append(hints, keyhint.Bind("c", "copy remote"))
		}
		hints = append(hints, keyhint.Bind("esc", "back"))
	default:
		hints = []keyhint.Binding{keyhint.Bind("tab", "switch"), keyhint.Bind("b", "branch/tag")}
		if m.tab == tabHistory {
			hints = append(hints, keyhint.Bind("enter", "view rev"))
			if m.multiPage() {
				hints = append(hints, keyhint.Bind("←/→ h/l", "page"))
			}
		}
		if m.remoteAddr != "" {
			hints = append(hints, keyhint.Bind("c", "copy remote"))
		}
		if len(m.back) > 0 {
			hints = append(hints, keyhint.Bind("esc", "prev rev"), keyhint.Bind("q", "list"))
		} else {
			hints = append(hints, keyhint.Bind("esc", "back"))
		}
	}
	return m.styles.keys.Line(hints...)
}

// maxWidth is the usable content width (never below 1).
func (m Model) maxWidth() int {
	return max(m.width, 1)
}

// truncate shortens plain text to at most width cells, marking the cut with
// "…". A non-positive width yields "".
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	return ansi.Truncate(s, width, "…")
}

// window returns exactly height lines from lines starting at offset, padding
// with blank lines when fewer remain.
func window(lines []string, offset, height int) []string {
	height = max(height, 1)
	offset = max(min(offset, len(lines)), 0)
	end := min(offset+height, len(lines))
	out := make([]string, 0, height)
	out = append(out, lines[offset:end]...)
	for len(out) < height {
		out = append(out, "")
	}
	return out
}

// fitHeight pads or truncates s to exactly height lines.
func fitHeight(s string, height int) string {
	height = max(height, 1)
	lines := strings.Split(s, "\n")
	if len(lines) > height {
		lines = lines[:height]
	}
	for len(lines) < height {
		lines = append(lines, "")
	}
	return strings.Join(lines, "\n")
}
