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
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

// dateLayout is how commit dates are shown in the History tab.
const dateLayout = "2006-01-02"

// View renders the whole screen at its full size: the header, control row and
// tab bar on top, the active tab (or the ref picker when open) in the middle,
// and the key hints at the bottom. Every line is clipped to the screen width.
//
// Blocks are stacked with stack rather than lipgloss.JoinVertical: every line
// is left-aligned already, so padding them to a common width would only cost
// a measurement of each.
func (m Model) View() string {
	var out string
	if m.uninitialized() {
		out = m.uninitializedView()
	} else {
		out = stack(m.topView(), "", m.contentView(max(m.contentH, 1)), "", m.footerView())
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
	return stack(header, "", fitHeight(note, h), "", footer)
}

// topView stacks the header, control row and tab bar.
func (m Model) topView() string {
	return stack(m.headerView(), "", m.controlRow(), "", m.tabBarOrFile())
}

// tabBarOrFile is the tab bar, or the open file's path in its place.
func (m Model) tabBarOrFile() string {
	if m.diff.commit != "" {
		return m.diffBar()
	}
	if m.file.path != "" {
		return m.fileBar()
	}
	return m.tabBar()
}

// headerView is the repository name and its full description, wrapped to the
// screen width: the one layout rendered for the current width, if any.
func (m Model) headerView() string {
	if m.headerFor != 0 && m.headerFor == m.width {
		return m.header
	}
	return m.renderHeader()
}

// renderHeader renders headerView.
func (m Model) renderHeader() string {
	name := m.styles.name.Render(m.repo.Name)
	desc := strings.TrimSpace(m.repo.Description)
	if desc == "" {
		return name
	}
	return stack(name, "", m.styles.desc.Width(m.maxWidth()).Render(desc))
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
	return left + "  " + m.styles.subject.Render(widget.Truncate(m.tipCommit.Subject, room))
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
		hash = git.ShortHash(m.rev)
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
	return stack(bar, rule)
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
	if m.diff.commit != "" {
		return m.diffView(height)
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
		if note, ok := m.readmeNote(); ok {
			return fitHeight(note, height)
		}
		if m.readmeKey.id != m.rev {
			return fitHeight(m.styles.dim.Render("Rendering…"), height)
		}
		return fitHeight(m.readmeView(), height)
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
	if m.pickerBase {
		body = append(body, m.styles.pickerHeader.Render("Compare "+git.ShortHash(m.diff.commit)+" against"), "")
	}
	switch {
	case !m.refsLoaded:
		body = append(body, m.styles.dim.Render("loading branches and tags…"))
	case m.picker.empty() && m.refsErr != nil:
		body = append(body, m.styles.dim.Render("Failed to list refs:\n"+m.refsErr.Error()))
	case m.picker.empty():
		body = append(body, m.styles.dim.Render("no branches or tags"))
	default:
		rows, _ := m.picker.rows()
		height := min(m.pickerListHeight(), len(rows))
		start := max(min(m.pickerScroll, len(rows)-height), 0)
		for _, r := range rows[start : start+height] {
			body = append(body, m.picker.renderRow(m.styles, r))
		}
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
	if m.pickerBase {
		return max(m.contentH-4, 1) // the title and a blank line
	}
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

	if len(m.codeEntries) == 0 {
		return stack(crumb, fitHeight(m.styles.dim.Render("(empty)"), listH))
	}
	// Only the rows in view are rendered.
	start := max(min(m.codeScroll, len(m.codeEntries)), 0)
	end := min(start+listH, len(m.codeEntries))
	rows := make([]string, 0, listH)
	for i := start; i < end; i++ {
		rows = append(rows, m.entryRow(m.codeEntries[i], i == m.codeCursor))
	}
	return stack(crumb, strings.Join(window(rows, 0, listH), "\n"))
}

// missingNote says which path the revision lacks, relative to the directory
// shown in its place.
func (m Model) missingNote() string {
	rel := m.codeMissing
	if m.codePath != "" {
		rel = strings.TrimPrefix(rel, m.codePath+"/")
	}
	return rel + " not found at " + git.ShortHash(m.rev)
}

// codeListHeight is how many listing rows fit under the breadcrumb.
func (m Model) codeListHeight() int {
	return max(m.contentH-1, 1)
}

// codeListed reports whether a non-empty listing is loaded for the pinned
// revision and directory.
func (m Model) codeListed() bool {
	return m.codeKey == codeKey(m.rev, m.codePath) && m.codeErr == nil && len(m.codeEntries) > 0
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
	return marker + style.Render(widget.Truncate(label, m.maxWidth()-2))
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

	body := strings.Join(m.historyWindow(m.histScroll, m.historyListHeight()), "\n")
	if !m.multiPage() {
		return body
	}
	// A multi-page history reserves a blank line and the page indicator
	// below the list.
	return stack(body, "", m.pageIndicator())
}

// pageIndicator is the History page indicator.
func (m Model) pageIndicator() string {
	return m.styles.page.Indicator(m.histPage, m.histPage > 0, m.histHasNext)
}

// historyListHeight is how many commit lines fit above the page indicator.
func (m Model) historyListHeight() int {
	if m.multiPage() {
		return max(m.contentH-2, 1)
	}
	return max(m.contentH, 1)
}

// The History list is one row per commit, with the active commit's body
// expanded below its row, fenced by a blank line above and below.

// historyListed reports whether a non-empty page is loaded for the pinned
// revision.
func (m Model) historyListed() bool {
	return m.histRev == m.rev && m.histErr == nil && len(m.commits) > 0
}

// activeBody is the expanded body of the active commit: its lines fenced by
// blank ones, or nil when it has no body.
func (m Model) activeBody() []string {
	if m.histCursor >= len(m.commits) {
		return nil
	}
	body := m.commitBody(m.commits[m.histCursor])
	if len(body) == 0 {
		return nil
	}
	return append(append([]string{""}, body...), "")
}

// historySpan is where the active commit's row and body lie in the list
// (start..end, for follow to keep in view), and how many lines the list has.
func (m Model) historySpan() (start, end, total int) {
	n := len(m.activeBody())
	return m.histCursor, m.histCursor + n, len(m.commits) + n
}

// historyWindow renders height lines of the list from offset, padded with
// blank lines. Only the commit rows in view are rendered.
func (m Model) historyWindow(offset, height int) []string {
	out := make([]string, 0, height)
	body := m.activeBody()
	line := 0 // the list line the next row is on
	for i, c := range m.commits {
		if line >= offset+height {
			break
		}
		active := i == m.histCursor
		if line >= offset {
			out = append(out, m.commitRow(c, active))
		}
		line++
		if active {
			for _, l := range body {
				if line >= offset {
					out = append(out, l)
				}
				line++
			}
		}
	}
	return window(out, 0, height)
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
	hash := git.ShortHash(c.Hash)
	date := c.Committer.When.Format(dateLayout)

	more := !active && hasBody(c)
	// The subject gets what is left after the hash and the date, keeping
	// at least two columns before the date.
	room := m.maxWidth() - (2 + len(hash) + 1) - (2 + len(date))
	if more {
		room -= 2 // " …"
	}
	left := marker + m.styles.hash.Render(hash) + " " + m.styles.subject.Render(widget.Truncate(c.Subject, room))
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

// footerView is the key hints, tailored to the screen's state, on one line.
// Hints that do not fit are left out, least useful first, behind "? more";
// with help expanded ("?") they are all shown, over as many lines as they
// need.
func (m Model) footerView() string {
	hints := m.hints()
	line, cut := m.styles.keys.Fit(m.maxWidth(), keyhint.Bind("?", "more"), hints...)
	if cut && m.helpOpen {
		return m.styles.keys.Wrap(m.maxWidth(), append(hints, keyhint.Bind("?", "less"))...)
	}
	return line
}

// hints are the key hints for the screen's state. Their Drop ranks order
// which are left out first when the line is too narrow.
func (m Model) hints() []keyhint.Binding {
	switch {
	case m.pickerOpen && m.hashTyping:
		return []keyhint.Binding{keyhint.Bind("enter", "go"), keyhint.Bind("esc", "cancel")}
	case m.pickerOpen:
		return []keyhint.Binding{keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "select"), keyhint.Bind(":", "commit").Dropped(1), keyhint.Bind("esc/q", "cancel")}
	case m.git == nil:
		return []keyhint.Binding{keyhint.Bind("esc/q", "back")}
	case m.file.finding:
		return []keyhint.Binding{keyhint.Bind("enter", "find"), keyhint.Bind("esc", "cancel")}
	case m.diff.commit != "":
		return m.diffHints()
	case m.file.path != "":
		return m.fileHints()
	}
	var hints []keyhint.Binding
	if m.uninitialized() {
		if m.remoteAddr != "" {
			hints = append(hints, keyhint.Bind("c", "copy remote").Dropped(1))
		}
		return append(hints, keyhint.Bind("esc/q", "back"))
	}
	hints = []keyhint.Binding{keyhint.Bind("tab", "switch"), keyhint.Bind("b", "branch/tag").Dropped(3)}
	if m.tab == tabCode {
		hints = append(hints, keyhint.Bind("d", "diff").Dropped(1))
	}
	if m.tab == tabHistory {
		hints = append(hints, keyhint.Bind("enter", "view rev").Dropped(1), keyhint.Bind("d", "diff").Dropped(1))
		if m.multiPage() {
			hints = append(hints, keyhint.Bind("←/→ h/l", "page").Dropped(2))
		}
	}
	if m.remoteAddr != "" {
		hints = append(hints, keyhint.Bind("c", "copy remote").Dropped(5))
	}
	if len(m.back) > 0 {
		return append(hints, keyhint.Bind("esc/q", "prev rev"))
	}
	return append(hints, keyhint.Bind("esc/q", "back"))
}

// maxWidth is the usable content width (never below 1).
func (m Model) maxWidth() int {
	return max(m.width, 1)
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

// stack puts blocks of lines one under another, left-aligned.
func stack(blocks ...string) string {
	return strings.Join(blocks, "\n")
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
