// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
)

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
	return stack(header, "", text.Fit(note, h), "", footer)
}

// topView stacks the header, control row and tab bar.
func (m Model) topView() string {
	return stack(m.headerView(), "", m.controlRow(), "", m.tabBarOrFile())
}

// tabBarOrFile is the tab bar, or the open file's path in its place.
func (m Model) tabBarOrFile() string {
	if m.diff.IsOpen() {
		return m.diff.Bar(m.fileNotice)
	}
	if m.file.IsOpen() {
		return m.file.Bar(m.fileNotice)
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
		return text.Fit(note, height)
	}
	if m.picker.IsOpen() {
		return text.Fit(m.picker.View(), height)
	}
	if m.diff.IsOpen() {
		return text.Fit(m.diff.View(), height)
	}
	if m.file.IsOpen() {
		return text.Fit(m.file.View(), height)
	}
	switch m.tab {
	case tabCode:
		return m.codeView(height)
	case tabHistory:
		return text.Fit(m.history.View(), height)
	default:
		if m.readmeRev != m.rev {
			return text.Fit(m.styles.dim.Render("Loading…"), height)
		}
		if note, ok := m.readmeNote(); ok {
			return text.Fit(note, height)
		}
		if m.readmeKey.id != m.rev {
			return text.Fit(m.styles.dim.Render("Rendering…"), height)
		}
		return text.Fit(m.readmeView(), height)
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
	case m.picker.IsOpen():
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

// codeView renders the file browser: a path breadcrumb and the directory
// listing, windowed to keep the cursor in view.
func (m Model) codeView(height int) string {
	if m.codeKey != codeKey(m.rev, m.codePath) {
		return text.Fit(m.styles.dim.Render("Loading…"), height)
	}
	if m.codeErr != nil {
		return text.Fit(m.styles.dim.Render("Failed to load tree:\n"+m.codeErr.Error()), height)
	}

	crumb := m.styles.dim.Render("/" + m.codePath)
	if m.codeMissing != "" {
		crumb += m.styles.dim.Render("  · " + m.missingNote())
	}
	listH := m.codeListHeight()

	if len(m.codeEntries) == 0 {
		return stack(crumb, text.Fit(m.styles.dim.Render("(empty)"), listH))
	}
	// Only the rows in view are rendered.
	start := max(min(m.codeScroll, len(m.codeEntries)), 0)
	end := min(start+listH, len(m.codeEntries))
	rows := make([]string, 0, listH)
	for i := start; i < end; i++ {
		rows = append(rows, m.entryRow(m.codeEntries[i], i == m.codeCursor))
	}
	return stack(crumb, strings.Join(text.Window(rows, 0, listH), "\n"))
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
	case m.picker.IsOpen():
		return m.picker.Hints()
	case m.git == nil:
		return []keyhint.Binding{keyhint.Bind("esc/q", "back")}
	case m.file.Finding():
		return m.file.Hints()
	case m.diff.IsOpen():
		return m.diff.Hints()
	case m.file.IsOpen():
		extra := []keyhint.Binding{keyhint.Bind("b", "branch/tag").Dropped(4)}
		if m.remoteAddr != "" {
			extra = append(extra, keyhint.Bind("c", "copy remote").Dropped(5))
		}
		return m.file.Hints(extra...)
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
		hints = append(hints, m.history.Hints()...)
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

// stack puts blocks of lines one under another, left-aligned.
func stack(blocks ...string) string {
	return strings.Join(blocks, "\n")
}
