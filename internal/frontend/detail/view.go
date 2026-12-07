// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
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
// no refs. With the Manage tab offered, the tab bar stays, the notice in
// place of the Code tab.
func (m Model) uninitializedView() string {
	header := m.headerView()
	if m.notice != "" {
		header = stack(header, "", m.styles.notice.Render(widget.Truncate(m.notice, m.maxWidth())))
	}
	hints := m.footerView()
	h := max(m.height-lipgloss.Height(header)-lipgloss.Height(hints)-2, 1)
	note := m.styles.dim.Render("This repository is not initialized.")
	if !m.manage.Available() && len(m.plugins) == 0 {
		return stack(header, "", text.Fit(note, h), "", hints)
	}
	if m.diff.IsOpen() { // a plugin tab's
		h = max(h-m.diff.BarHeight()-1, 1)
		return stack(header, "", m.diff.Bar(m.fileNotice), "", text.Fit(m.diff.View(), h), "", hints)
	}
	if i, ok := m.pluginShown(); ok {
		note = m.plugins[i].tab.View()
	} else if m.tab == tabManage {
		note = m.manage.View()
	}
	h = max(h-tabBarHeight-1, 1)
	return stack(header, "", m.tabBar(), "", text.Fit(note, h), "", hints)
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

// barHeight is how many lines tabBarOrFile renders, without rendering it.
func (m Model) barHeight() int {
	switch {
	case m.diff.IsOpen():
		return m.diff.BarHeight()
	case m.file.IsOpen():
		return m.file.BarHeight()
	}
	return tabBarHeight
}

const (
	controlRowHeight = 1 // controlRow is one line, its subject truncated
	tabBarHeight     = 2 // tabBar is the labels and the rule under them
)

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
	if len(m.labels.notes) > 0 {
		// By the name, as far as there is room.
		room := m.maxWidth() - lipgloss.Width(name) - 2
		if room > 0 {
			name += "  " + m.styles.dim.Render(widget.Truncate(strings.Join(m.labels.notes, " · "), room))
		}
	}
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
		if m.notice != "" {
			return m.styles.notice.Render(widget.Truncate(m.notice, m.maxWidth()))
		}
		return m.styles.dim.Render("…")
	}
	left := m.styles.refButton.Render(m.ref.Name) + " " + m.styles.dim.Render(m.refNote())

	switch {
	case m.notice != "":
		// In place of the subject, until the next key.
		room := m.maxWidth() - lipgloss.Width(left) - 2
		return left + "  " + m.styles.notice.Render(widget.Truncate(m.notice, room))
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
			labels[i] = m.styles.tabActive.Render(m.label(t))
		} else {
			labels[i] = m.styles.tabInactive.Render(m.label(t))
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
	if i, ok := m.pluginShown(); ok {
		return text.Fit(m.plugins[i].tab.View(), height)
	}
	switch m.tab {
	case tabCode:
		return text.Fit(m.code.View(), height)
	case tabHistory:
		return text.Fit(m.history.View(), height)
	case tabManage:
		return text.Fit(m.manage.View(), height)
	default:
		return text.Fit(m.readme.View(), height)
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
	case m.ref.Full == "" && m.head.err != nil:
		return m.styles.dim.Render("Failed to read HEAD:\n" + m.head.err.Error()), true
	case m.ref.Full == "" && m.head.none && m.refs.loaded && m.refs.err != nil:
		return m.styles.dim.Render("Failed to list refs:\n" + m.refs.err.Error()), true
	case m.tipErr != nil:
		return m.styles.dim.Render("Failed to resolve " + m.ref.Name + ":\n" + m.tipErr.Error()), true
	case m.rev == "":
		return m.styles.dim.Render("Loading…"), true
	}
	return "", false
}

// footerView is the key hints, tailored to the screen's state, on one line.
// Hints that do not fit are left out, least useful first, behind "? more";
// with help expanded ("?") they are all shown, over as many lines as they
// need.
func (m Model) footerView() string {
	return m.footer.View(m.hints()...)
}

// hints are the key hints for the screen's state. Their Drop ranks order
// which are left out first when the line is too narrow.
func (m Model) hints() []keyhint.Binding {
	switch {
	case m.picker.IsOpen():
		return m.picker.Hints()
	case m.git == nil:
		return []keyhint.Binding{keyhint.Bind("esc/q", "back")}
	case m.file.Typing():
		return m.file.Hints()
	case m.diff.IsOpen():
		return m.diff.Hints()
	case m.file.IsOpen():
		extra := []keyhint.Binding{keyhint.Bind("b", "branch/tag").Dropped(4)}
		if m.remoteAddr != "" {
			extra = append(extra, keyhint.Bind("c", "copy remote").Dropped(5), linkHint.Dropped(6))
		}
		return m.file.Hints(extra...)
	}
	if m.onManage() && m.manage.Typing() {
		return m.manage.Hints()
	}
	shown, onPlugin := m.pluginShown()
	if onPlugin && m.plugins[shown].tab.Typing() {
		return m.plugins[shown].tab.Hints()
	}
	var hints []keyhint.Binding
	if m.uninitialized() {
		if m.manage.Available() || len(m.plugins) > 0 {
			hints = append(hints, keyhint.Bind("tab", "switch"))
		}
		if m.onManage() {
			hints = append(hints, m.manage.Hints()...)
		}
		if onPlugin {
			hints = append(hints, m.plugins[shown].tab.Hints()...)
		}
		if m.remoteAddr != "" {
			hints = append(hints, keyhint.Bind("c", "copy remote").Dropped(1), linkHint.Dropped(2))
		}
		return append(hints, keyhint.Bind("esc/q", "back"))
	}
	hints = []keyhint.Binding{keyhint.Bind("tab", "switch"), keyhint.Bind("b", "branch/tag").Dropped(3)}
	if m.onManage() {
		hints = append(hints, m.manage.Hints()...)
	}
	if m.tab == tabCode {
		hints = append(hints, m.code.Hints()...)
	}
	if m.tab == tabHistory {
		hints = append(hints, m.history.Hints()...)
	}
	if onPlugin {
		hints = append(hints, m.plugins[shown].tab.Hints()...)
	}
	if m.remoteAddr != "" {
		hints = append(hints, keyhint.Bind("c", "copy remote").Dropped(5), linkHint.Dropped(6))
	}
	if len(m.back) > 0 {
		return append(hints, keyhint.Bind("esc/q", "prev rev"))
	}
	return append(hints, keyhint.Bind("esc/q", "back"))
}

// linkHint is y and Y's: they copy the command that has what is shown,
// shown or raw.
var linkHint = keyhint.Bind("y/Y", "copy link/raw")

// maxWidth is the usable content width (never below 1).
func (m Model) maxWidth() int {
	return max(m.width, 1)
}

// stack puts blocks of lines one under another, left-aligned.
func stack(blocks ...string) string {
	return strings.Join(blocks, "\n")
}
