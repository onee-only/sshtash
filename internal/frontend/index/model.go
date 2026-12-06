// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package index implements the repository index screen. It wraps a bubbles
// list.Model with a custom item delegate and is responsible only for
// presentation: the listing comes from a Loader, so the screen does not know
// where repositories are stored.
package index

import (
	"context"
	"slices"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/components/footer"
	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Loader returns the repositories to display per the given options (ordering,
// direction, and filter query). It runs inside a tea.Cmd, off the UI
// goroutine, so it may do blocking I/O, which gives up as ctx is done: as
// another load supersedes it.
type Loader func(ctx context.Context, opts metadata.ListOptions) ([]metadata.Repo, error)

// Tagger is the words to show by repositories' names, by Path: the
// plugins', as "(mirror)". It runs with the Loader, in its ctx.
type Tagger func(ctx context.Context, repos []metadata.Repo) map[string][]string

// maxListWidth caps how wide the repository list is allowed to grow. On wider
// terminals the list block is centered within the available space rather than
// stretching edge to edge, which keeps rows readable.
const maxListWidth = 88

// listIndent is the left padding the item delegate applies to each row's text
// (see itemStyles.base). The search line and page indicator are indented by the
// same amount so they line up with the list's text column.
const listIndent = 2

// reposLoadedMsg is emitted when the Loader finishes. id is the load it
// answers, so a reply overtaken by a newer load (the sort or filter changed
// meanwhile) is dropped.
type reposLoadedMsg struct {
	id    uint64
	repos []metadata.Repo
	tags  map[string][]string // by Path
	err   error
}

// retaggedMsg is the tags of the load id's repositories, asked for again.
type retaggedMsg struct {
	id   uint64
	tags map[string][]string // by Path
}

// relabeledMsg: the tags may have changed (see WithTags).
type relabeledMsg struct{}

// SelectedMsg is emitted when the user activates a repository (presses enter).
// The parent model can use this to push a detail view.
type SelectedMsg struct {
	Repo metadata.Repo
}

// Model is the repository listing screen.
type Model struct {
	loader    Loader
	tagger    Tagger                // nil for no tags
	relabeled func(tea.Msg) tea.Cmd // waits for the tags to change; nil if they do not
	styles    styles

	// ctx is what the loads run in (see WithContext); load is the
	// latest, stopped as another supersedes it.
	ctx  context.Context
	load job.Job

	list    list.Model
	loading bool
	listed  uint64 // the load whose listing is shown, to tag again
	// retag is that the tags may have changed as a load ran, after it
	// asked for them: it asks again once it is done.
	retag bool
	err   error

	sort  sortMode
	query string // the active filter query, empty when unfiltered

	filtering bool            // whether the inline search input is active
	filter    textinput.Model // search query input, shown above the footer
	footer    footer.Model    // the key hints, folded or showing the full key map

	create   Creator        // makes repositories; nil when the screen cannot
	creating bool           // the form for a new repository is shown
	form     repoform.Model // the new repository's name and description
	notice   string         // a note above the footer until the next key

	width  int
	height int
}

// New builds a repo list screen backed by loader.
func New(loader Loader) Model {
	return newModel(loader, time.Now)
}

// newModel is New with the clock relative times are told by.
func newModel(loader Loader, now func() time.Time) Model {
	st := defaultStyles()

	l := list.New(nil, newDelegate(st, now), 0, 0)
	// Model composes and draws the title line itself (heading left, sort
	// indicator flush right) so the sort indicator can reach the edge, which
	// the list's own title bar prevents by reserving a status-message gap.
	l.SetShowTitle(false)
	l.SetShowStatusBar(false)
	// The index screen draws its own footer (hints, help, and the inline search
	// input) and its own page indicator, so the list's built-in help, "/"
	// filter, and pagination display are disabled.
	l.SetShowHelp(false)
	l.SetShowPagination(false)
	l.SetFilteringEnabled(false)
	l.DisableQuitKeybindings() // the parent model owns quitting

	ti := textinput.New()
	ti.Prompt = ""
	ti.CharLimit = 128
	ti.SetWidth(24)
	// A cursor that does not blink needs no timer messages.
	is := ti.Styles()
	is.Cursor.Blink = false
	ti.SetStyles(is)

	return Model{
		ctx:     context.Background(),
		loader:  loader,
		styles:  st,
		list:    l,
		loading: true,
		filter:  ti,
		footer:  footer.New(st.keys),
		form:    repoform.New(st.form, "create"),
	}
}

// titleView builds the title line: the "Repositories" heading on the left and
// the current sort indicator flush with the right edge of the list width.
func (m Model) titleView() string {
	heading := m.styles.title.Render("Repositories")
	sortInfo := m.styles.sort.Render("sort: " + m.sort.label())

	gap := m.listWidth() - lipgloss.Width(heading) - lipgloss.Width(sortInfo)
	if gap < 1 {
		// Not enough room for the sort indicator; show the heading alone.
		return heading
	}
	return heading + strings.Repeat(" ", gap) + sortInfo
}

// WithContext has the loads run in ctx: the session's, say, so that a load
// running as it ends gives up.
func (m Model) WithContext(ctx context.Context) Model {
	m.ctx = ctx
	return m
}

// WithTags shows the words tagger gives by the repositories' names, asked
// for again each time relabeled, a command waiting for them to change
// that replies its message once they may have, does (nil if they do not).
func (m Model) WithTags(tagger Tagger, relabeled func(tea.Msg) tea.Cmd) Model {
	m.tagger, m.relabeled = tagger, relabeled
	return m
}

// Init kicks off the initial repository load, and waits for the tags to
// change.
func (m *Model) Init() tea.Cmd {
	return tea.Batch(m.relabelCmd(), m.loadCmd())
}

// Owns reports whether msg is the index's whatever screen is shown: what
// keeps its tags up to date, which it waits for again only as it is told
// them (see WithTags).
func Owns(msg tea.Msg) bool {
	switch msg.(type) {
	case relabeledMsg, retaggedMsg:
		return true
	}
	return false
}

// relabelCmd waits for the tags to change; nil if they do not.
func (m Model) relabelCmd() tea.Cmd {
	if m.relabeled == nil || m.tagger == nil {
		return nil
	}
	return m.relabeled(relabeledMsg{})
}

// retagCmd asks for the tags of the repositories listed again.
func (m Model) retagCmd() tea.Cmd {
	if m.tagger == nil || m.loading || m.err != nil {
		return nil // the load under way, if one is, asks
	}
	id, tagger, ctx := m.listed, m.tagger, m.ctx
	repos := make([]metadata.Repo, 0, len(m.list.Items()))
	for _, it := range m.list.Items() {
		if it, ok := it.(item); ok {
			repos = append(repos, it.repo)
		}
	}
	return func() tea.Msg {
		return retaggedMsg{
			id:   id,
			tags: tagger(ctx, repos),
		}
	}
}

// loadCmd starts a load with the current sort and filter options, off the UI
// goroutine, superseding any load still running: it is cancelled.
func (m *Model) loadCmd() tea.Cmd {
	m.load.Stop()
	var ctx context.Context
	m.load, ctx = job.Start(m.ctx)
	m.loading = true
	id, loader, tagger, opts := m.load.ID(), m.loader, m.tagger, m.listOptions()
	return func() tea.Msg {
		repos, err := loader(ctx, opts)
		msg := reposLoadedMsg{
			id:    id,
			repos: repos,
			err:   err,
		}
		if err == nil && tagger != nil {
			msg.tags = tagger(ctx, repos)
		}
		return msg
	}
}

// Typing reports whether keys are typed into the screen, in the inline search
// or the form for a new repository, in which case the parent model should not
// treat keys like "q" as commands.
func (m Model) Typing() bool {
	return m.filtering || m.creating
}

// Refresh reloads the list, as when returning to the screen.
func (m Model) Refresh() (Model, tea.Cmd) {
	cmd := m.loadCmd()
	return m, cmd
}

// SetNotice shows s above the footer until the next key.
func (m Model) SetNotice(s string) Model {
	m.notice = s
	m.relayout()
	return m
}

// SetSize resizes the screen and its inner list. The screen owns its whole
// height: the inner list gets what remains after the title line and the footer
// (whose height varies with the search line and expanded help). The list is
// capped at maxListWidth; any extra terminal width is used by View to center
// the list.
func (m Model) SetSize(width, height int) Model {
	m.width = width
	m.height = height
	m.footer = m.footer.SetWidth(width)
	m.form = m.form.SetWidth(m.listWidth() - listIndent)
	m.relayout()
	return m
}

// titleHeight is the number of lines the title line occupies, including the
// blank line separating it from the list.
const titleHeight = 2

// listHeight is the height available to the inner list: the full height minus
// the title line and the footer.
func (m Model) listHeight() int {
	h := m.height - titleHeight - m.footerHeight()
	if h < 1 {
		return 1
	}
	return h
}

// listWidth is the width the inner list is laid out at: the available width,
// capped at maxListWidth.
func (m Model) listWidth() int {
	if m.width < maxListWidth {
		return m.width
	}
	return maxListWidth
}

// Update handles messages for the list screen.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if _, ok := msg.(tea.KeyPressMsg); ok && m.notice != "" {
		m.notice = ""
		m.relayout()
	}
	if m.creating {
		switch msg.(type) {
		case tea.KeyPressMsg, tea.PasteMsg, repoform.SubmitMsg, repoform.CancelMsg, createdMsg:
			return m.updateCreating(msg)
		}
	}
	if paste, ok := msg.(tea.PasteMsg); ok {
		if !m.filtering {
			return m, nil
		}
		paste.Content = widget.OneLine(paste.Content)
		var cmd tea.Cmd
		m.filter, cmd = m.filter.Update(paste)
		return m, cmd
	}
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m = m.SetSize(msg.Width, msg.Height)
		return m, nil

	case relabeledMsg:
		// Waiting first, then asking: no change is missed.
		m.retag = m.loading
		return m, tea.Batch(m.relabelCmd(), m.retagCmd())

	case retaggedMsg:
		if msg.id != m.listed || m.loading {
			return m, nil
		}
		items := slices.Clone(m.list.Items())
		for i, it := range items {
			if it, ok := it.(item); ok {
				it.tags = msg.tags[it.repo.Path]
				items[i] = it
			}
		}
		return m, m.list.SetItems(items)

	case reposLoadedMsg:
		if !m.load.Is(msg.id) {
			return m, nil
		}
		m.load.Stop() // done: what it holds is let go
		m.listed = msg.id
		m.loading = false
		m.err = msg.err
		retag := m.retag
		m.retag = false
		if msg.err == nil {
			items := make([]list.Item, len(msg.repos))
			for i, r := range msg.repos {
				items[i] = item{
					repo: r,
					tags: msg.tags[r.Path],
				}
			}
			cmd := m.list.SetItems(items)
			// The list keeps the cursor where it was on its page, past the
			// end of a listing shorter than the one before: none would be
			// selected. The last is.
			if n := len(items); n > 0 && m.list.Index() >= n {
				m.list.Select(n - 1)
			}
			if retag {
				cmd = tea.Batch(cmd, m.retagCmd())
			}
			return m, cmd
		}
		return m, nil

	case tea.KeyPressMsg:
		if m.filtering {
			return m.updateFiltering(msg)
		}
		switch msg.String() {
		case "enter", "space":
			// While the list is loading, or failed to, what is under the
			// cursor is not on screen.
			if m.loading || m.err != nil {
				return m, nil
			}
			if it, ok := m.list.SelectedItem().(item); ok {
				return m, func() tea.Msg { return SelectedMsg{Repo: it.repo} }
			}
		case ":":
			// Start an inline search above the footer, seeded with the active
			// query so it can be refined rather than retyped. The search line
			// changes the footer height, so re-lay out the list.
			m.filtering = true
			m.filter.SetValue(m.query)
			m.relayout()
			return m, m.filter.Focus()
		case "?":
			// Toggle the expanded key map, which changes the footer height.
			m.footer = m.footer.Toggle()
			m.relayout()
			return m, nil
		case "n":
			if m.create != nil {
				return m.startCreate()
			}
		case "r":
			cmd := m.loadCmd()
			return m, cmd
		case "o":
			m.sort = m.sort.next()
			cmd := m.loadCmd()
			return m, cmd
		}
	}

	var cmd tea.Cmd
	m.list, cmd = m.list.Update(msg)
	return m, cmd
}

// relayout re-lays the inner list at the current size. It is called after
// anything that changes the footer height (toggling search or expanded help),
// since the screen owns its whole height.
func (m *Model) relayout() {
	m.list.SetSize(m.listWidth(), m.listHeight())
}

// updateFiltering handles keys while the inline search input is active: enter
// commits the query and reloads, esc cancels, and anything else edits the
// input. Both enter and esc dismiss the search line, so the list is re-laid
// out; whether the line stays (an active query) is handled by footerHeight.
func (m Model) updateFiltering(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "enter":
		m.filtering = false
		m.filter.Blur()
		m.query = strings.TrimSpace(m.filter.Value())
		m.relayout()
		cmd := m.loadCmd()
		return m, cmd
	case "esc":
		m.filtering = false
		m.filter.Blur()
		m.relayout()
		return m, nil
	}

	var cmd tea.Cmd
	m.filter, cmd = m.filter.Update(msg)
	return m, cmd
}

// View renders the whole screen at its full size: the title line, the list (or
// a loading/empty/error state), the optional search line, and the footer. The
// list block is centered within the screen width; the title, search line, and
// footer span the full width.
func (m Model) View() string {
	var body string
	switch {
	case m.creating:
		body = m.createView()
	case m.loading:
		body = m.styles.empty.Render("Loading repositories…")
	case m.err != nil:
		reason, _, _ := strings.Cut(m.err.Error(), "\n")
		body = m.styles.empty.Render("Failed to load repositories:\n" + ansi.Truncate(reason, max(m.listWidth()-m.styles.empty.GetHorizontalFrameSize(), 1), "…"))
	case len(m.list.Items()) == 0:
		body = m.styles.empty.Render(m.emptyMessage())
	default:
		// The list pads itself to its full height; trim the trailing blank
		// rows so the page indicator hugs the last repository row instead of
		// the bottom of the list region.
		body = trimTrailingBlank(m.list.View())
	}

	body = m.center(body)

	// Layout, top to bottom: title, the list body, then (when there is more
	// than one page) a blank line and the page indicator just below the list.
	// The footer is pinned to the bottom with the search line (when shown) a
	// blank line above it. A flexible spacer takes up the slack between the
	// list and the search/footer. The indicator's lines stay reserved in the
	// layout either way, so the list's height does not depend on its page
	// count.
	topParts := []string{
		m.center(m.titleView()),
		"", // blank line between title and list
		body,
	}
	if m.list.Paginator.TotalPages > 1 && !m.creating {
		topParts = append(topParts,
			"", // blank line between the list and the page indicator
			m.pageIndicator(),
		)
	}
	top := lipgloss.JoinVertical(lipgloss.Left, topParts...)

	var bottomParts []string
	if line := m.searchLine(); line != "" {
		bottomParts = append(bottomParts, line, "") // blank line below the search line
	}
	if m.notice != "" {
		bottomParts = append(bottomParts, m.listLine(m.styles.notice.Render(m.notice)), "")
	}
	bottomParts = append(bottomParts, m.footerView())
	bottom := lipgloss.JoinVertical(lipgloss.Left, bottomParts...)

	// Fill the gap with blank lines so bottom sits flush at m.height.
	slack := max(m.height-lipgloss.Height(top)-lipgloss.Height(bottom), 0)
	return top + "\n" + strings.Repeat("\n", slack) + bottom
}

// emptyMessage is shown when the list has no rows, tailored to whether a filter
// is active.
func (m Model) emptyMessage() string {
	if m.query != "" {
		return "No repositories match \"" + m.query + "\".\nPress : to edit the filter, or r to refresh."
	}
	return "No repositories found.\nPress r to refresh."
}

// listColumn places content in the list's text column: left-aligned and
// indented to match the item rows, within a listWidth-wide block that is
// centered in the screen the same way the list is. This keeps the search line
// and page indicator in the same column as the repository rows.
func (m Model) listColumn(content string) string {
	line := lipgloss.NewStyle().PaddingLeft(listIndent).Width(m.listWidth()).Render(content)
	return m.center(line)
}

// listLine is content as listColumn places it, cut to one line, as
// footerHeight counts it: however long a notice or a query.
func (m Model) listLine(content string) string {
	content, _, _ = strings.Cut(content, "\n")
	return m.listColumn(ansi.Truncate(content, max(m.listWidth()-listIndent, 1), "…"))
}

// searchLine is the line shown just above the page indicator while searching or
// whenever a query is active. It is left-aligned in the list column with the
// "search:" label highlighted and the query (or live input) borderless. It is
// empty when there is nothing to show, in which case footerHeight omits its
// line.
func (m Model) searchLine() string {
	label := m.styles.searchLabel.Render("search: ")
	switch {
	case m.filtering:
		return m.listLine(label + m.filter.View())
	case m.query != "":
		return m.listLine(label + m.query)
	default:
		return ""
	}
}

// pageIndicator is the line shown directly under the list when it has more
// than one page, in the list column.
func (m Model) pageIndicator() string {
	p := m.list.Paginator
	return m.listLine(m.styles.page.Indicator(p.Page, !p.OnFirstPage(), !p.OnLastPage()))
}

// footerView renders the key hints, centered: on one line, leaving out the
// least useful behind "? more" when they do not all fit, or with help
// expanded ("?") all of them, over as many lines as they need.
func (m Model) footerView() string {
	return lipgloss.PlaceHorizontal(m.width, lipgloss.Center, m.footer.View(m.hints()...))
}

// hints are the screen's key hints: the form's while it is shown, else the
// list's. Their Drop ranks order which are left out first when the line is
// too narrow.
func (m Model) hints() []keyhint.Binding {
	if m.creating {
		return m.form.Hints()
	}
	hints := []keyhint.Binding{
		keyhint.Bind("↑/↓", "move"),
		keyhint.Bind("←/→", "page").Dropped(3),
		keyhint.Bind(":", "search"),
		keyhint.Bind("o", "sort").Dropped(2),
		keyhint.Bind("r", "refresh").Dropped(4),
	}
	if m.create != nil {
		hints = append(hints, keyhint.Bind("n", "new").Dropped(1))
	}
	return append(hints, keyhint.Bind("enter", "open").Dropped(1), keyhint.Bind("esc/q", "back"))
}

// footerHeight is the vertical space reserved below the list: the hint lines
// (one, or more with help expanded), the
// page-indicator line and the blank line above it, plus the search line and its
// blank spacer when it is shown.
func (m Model) footerHeight() int {
	h := m.footer.Height(m.hints()...)
	h += 2 // blank line + page indicator
	if m.filtering || m.query != "" {
		h += 2 // search line + blank line
	}
	if m.notice != "" {
		h += 2 // notice + blank line
	}
	return h
}

// center horizontally centers body within the screen width. body is laid out at
// listWidth, so any extra width becomes equal left/right margins.
func (m Model) center(body string) string {
	if m.width <= 0 {
		return body
	}
	return lipgloss.PlaceHorizontal(m.width, lipgloss.Center, body)
}

// trimTrailingBlank drops trailing lines that are empty or all spaces, so a
// block padded to a fixed height collapses to its visible content.
func trimTrailingBlank(s string) string {
	lines := strings.Split(s, "\n")
	end := len(lines)
	for end > 0 && strings.TrimSpace(lines[end-1]) == "" {
		end--
	}
	return strings.Join(lines[:end], "\n")
}

// sortMode is a (field, direction) pair the "o" key cycles through. The cycle
// is fixed and covers every combination the catalog supports.
type sortMode struct {
	order     metadata.OrderBy
	direction metadata.Direction
}

// sortCycle is the order the "o" key steps through. Name starts ascending
// (A→Z), which reads more naturally than Z→A.
var sortCycle = []sortMode{
	{metadata.OrderByUpdate, metadata.DirDesc},
	{metadata.OrderByUpdate, metadata.DirAsc},
	{metadata.OrderByCreated, metadata.DirDesc},
	{metadata.OrderByCreated, metadata.DirAsc},
	{metadata.OrderByName, metadata.DirAsc},
	{metadata.OrderByName, metadata.DirDesc},
}

// next returns the following sort mode in the cycle, wrapping around.
func (s sortMode) next() sortMode {
	for i, c := range sortCycle {
		if c == s {
			return sortCycle[(i+1)%len(sortCycle)]
		}
	}
	return sortCycle[0]
}

// label is the human sort label, e.g. "updated(desc)" or "name(asc)".
func (s sortMode) label() string {
	field := "updated"
	switch s.order {
	case metadata.OrderByCreated:
		field = "created"
	case metadata.OrderByName:
		field = "name"
	}
	dir := "desc"
	if s.direction == metadata.DirAsc {
		dir = "asc"
	}
	return field + "(" + dir + ")"
}

// listOptions builds the ListOptions for the current sort and query.
func (m Model) listOptions() metadata.ListOptions {
	return metadata.ListOptions{
		OrderBy:   m.sort.order,
		Direction: m.sort.direction,
		Query:     m.query,
	}
}
