// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package detail implements the repository detail screen, shown when a
// repository is activated from the index. It is laid out as a header (name and
// description), a control row (revision picker and the revision's tip commit), a
// tab bar (README / Code / History, with README shown only when the revision
// has one), and the active tab's content below. The clone address is copied
// with a key binding rather than an on-screen button.
//
// Like the index screen it depends only on injected interfaces: a Git reader
// for the selected repository (so the screen is testable with a fake and knows
// nothing about how repositories are opened) and the catalog metadata for the
// header.
package detail

import (
	"fmt"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/glamour"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// logPageSize is how many commits the History tab shows per page.
const logPageSize = 50

// BackMsg is emitted when the user leaves the detail screen (esc). The parent
// returns to the repository index.
type BackMsg struct{}

// tab identifies which content tab is active.
type tab int

const (
	tabReadme tab = iota
	tabCode
	tabHistory
)

// label is the tab's display name.
func (t tab) label() string {
	switch t {
	case tabCode:
		return "Code"
	case tabHistory:
		return "History"
	default:
		return "README"
	}
}

// showReadme reports whether the README tab is offered for the current
// revision. It is hidden only once a load has confirmed the revision has no
// README, so the default README tab does not flicker in while it loads.
func (m Model) showReadme() bool {
	return m.readmeRef != m.ref || m.readmeFound
}

// visibleTabs is the ordered list of tabs to show. README is dropped when the
// revision has no README.
func (m Model) visibleTabs() []tab {
	if m.showReadme() {
		return []tab{tabReadme, tabCode, tabHistory}
	}
	return []tab{tabCode, tabHistory}
}

// Model is the repository detail screen.
type Model struct {
	repo       metadata.Repo
	git        Git
	remoteAddr string // clone address for the Copy button; "" when unknown
	dark       bool   // terminal background, selects the markdown style
	styles     styles

	ref       string      // selected revision (branch/tag name, or "HEAD")
	tipCommit *git.Commit // the revision's tip commit (control row)
	tipErr    error

	tab tab

	// Ref picker (dropdown), shown over the content area while open.
	branches   []git.Ref
	tags       []git.Ref
	picker     refPicker
	pickerOpen bool

	// README tab: raw markdown, rendered into the viewport.
	readme      viewport.Model
	readmeRaw   string
	readmeName  string
	readmeRef   string // ref the README was loaded for ("" = not loaded)
	readmeFound bool
	readmeErr   error

	// Code tab: directory listing at codePath.
	codePath    string
	codeEntries []git.TreeEntry
	codeCursor  int
	codeRef     string // ref+path the listing was loaded for ("" = not loaded)
	codeErr     error

	// History tab: one page of the commit log at a time.
	commits       []git.Commit
	histCursor    int
	histRef       string // ref the log was loaded for ("" = not loaded)
	histErr       error
	pageSize      int      // commits per page (logPageSize; overridable in tests)
	histPage      int      // current page index (0-based)
	histPageStart []string // start rev/hash of each loaded page, indexed by page
	histNextStart string   // start hash of the next page, "" when at the end

	width    int
	height   int
	contentH int // height available to the active tab's content
}

// New builds the detail screen for repo, reading its git data through g. The
// remote address (for the Copy button) is injected by the caller and may be
// empty until a real transport provides one.
func New(repo metadata.Repo, g Git, remoteAddr string) Model {
	// The default revision is HEAD's branch (a friendly name to show), falling
	// back to "HEAD" for a detached or unborn head. HeadRef is a cheap ref
	// read, so it is resolved here rather than asynchronously.
	ref := g.HeadRef()
	if ref == "" {
		ref = "HEAD"
	}
	return Model{
		repo:       repo,
		git:        g,
		remoteAddr: remoteAddr,
		dark:       true,
		styles:     defaultStyles(),
		readme:     viewport.New(),
		ref:        ref,
		pageSize:   logPageSize,
	}
}

// SetDark records the terminal background so the README is rendered with a
// matching markdown style.
func (m *Model) SetDark(dark bool) {
	if m.dark == dark {
		return
	}
	m.dark = dark
	m.renderReadme()
}

// Init kicks off the first loads for the default revision (set in New): the
// ref lists for the picker, the tip commit, and the README (the default tab).
func (m Model) Init() tea.Cmd {
	return tea.Batch(
		m.loadRefsCmd(),
		m.loadCommitCmd(m.ref),
		m.loadReadmeCmd(m.ref),
	)
}

// SetSize resizes the screen and recomputes the content region.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.layout()
}

// Update handles messages for the detail screen.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.SetSize(msg.Width, msg.Height)
		return m, nil

	case refsLoadedMsg:
		m.branches, m.tags = msg.branches, msg.tags
		return m, nil

	case commitLoadedMsg:
		if msg.ref == m.ref {
			m.tipCommit, m.tipErr = msg.commit, msg.err
			m.layout()
		}
		return m, nil

	case readmeLoadedMsg:
		if msg.ref == m.ref {
			m.applyReadme(msg)
			// If this revision has no README, its tab disappears; leave it
			// for the Code tab if it was active.
			if !m.readmeFound && m.tab == tabReadme {
				return m.switchTab(tabCode)
			}
		}
		return m, nil

	case treeLoadedMsg:
		if msg.ref == m.ref && msg.dir == m.codePath {
			m.codeEntries, m.codeErr = msg.entries, msg.err
			m.codeCursor = 0
			m.codeRef = codeKey(msg.ref, msg.dir)
		}
		return m, nil

	case logLoadedMsg:
		if msg.ref == m.ref {
			m.applyLog(msg)
		}
		return m, nil

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

// handleKey routes a key press, first to the picker when it is open, then to
// screen-level shortcuts, then to the active tab's content.
func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.pickerOpen {
		return m.handlePickerKey(msg)
	}

	switch msg.String() {
	case "esc":
		return m, func() tea.Msg { return BackMsg{} }
	case "tab":
		return m.cycleTab(1)
	case "shift+tab":
		return m.cycleTab(-1)
	case "b":
		return m.openPicker()
	case "c":
		return m.copyRemote()
	}

	return m.handleContentKey(msg)
}

// handlePickerKey handles keys while the ref dropdown is open.
func (m Model) handlePickerKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc", "b":
		m.pickerOpen = false
		return m, nil
	case "up", "k":
		m.picker = m.picker.move(-1)
		return m, nil
	case "down", "j":
		m.picker = m.picker.move(1)
		return m, nil
	case "enter":
		m.pickerOpen = false
		if ref, ok := m.picker.selected(); ok {
			return m.selectRef(ref.Name)
		}
		return m, nil
	}
	return m, nil
}

// openPicker builds and opens the ref dropdown, seeded on the current ref.
func (m Model) openPicker() (Model, tea.Cmd) {
	m.picker = newRefPicker(m.branches, m.tags, m.ref)
	m.pickerOpen = true
	return m, nil
}

// selectRef switches the active revision, invalidating every tab's cache, and
// reloads the tip commit and the active tab for the new revision.
func (m Model) selectRef(ref string) (Model, tea.Cmd) {
	if ref == m.ref {
		return m, nil
	}
	m.ref = ref
	m.tipCommit, m.tipErr = nil, nil
	m.readmeRef, m.codeRef, m.histRef = "", "", ""
	m.codePath = ""
	m.histPage, m.histPageStart, m.histNextStart = 0, nil, ""
	m.layout()
	return m, tea.Batch(m.loadCommitCmd(ref), m.ensureTabLoaded())
}

// cycleTab moves to the next (delta +1) or previous (delta -1) visible tab,
// wrapping around.
func (m Model) cycleTab(delta int) (Model, tea.Cmd) {
	tabs := m.visibleTabs()
	idx := 0
	for i, t := range tabs {
		if t == m.tab {
			idx = i
			break
		}
	}
	idx = (idx + delta + len(tabs)) % len(tabs)
	return m.switchTab(tabs[idx])
}

// switchTab changes the active tab, loading its content for the current
// revision if it has not been loaded yet.
func (m Model) switchTab(t tab) (Model, tea.Cmd) {
	m.tab = t
	return m, m.ensureTabLoaded()
}

// copyRemote copies the remote address to the clipboard. The action is bound to
// a key (there is no on-screen button); it is a no-op when no address is known.
func (m Model) copyRemote() (Model, tea.Cmd) {
	if m.remoteAddr == "" {
		return m, nil
	}
	return m, tea.SetClipboard(m.remoteAddr)
}

// handleContentKey routes navigation keys to the active tab.
func (m Model) handleContentKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch m.tab {
	case tabReadme:
		var cmd tea.Cmd
		m.readme, cmd = m.readme.Update(msg)
		return m, cmd
	case tabCode:
		return m.handleCodeKey(msg)
	case tabHistory:
		return m.handleHistoryKey(msg)
	}
	return m, nil
}

// handleCodeKey moves the cursor in the file browser and enters/leaves
// directories.
func (m Model) handleCodeKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.codeCursor > 0 {
			m.codeCursor--
		}
	case "down", "j":
		if m.codeCursor < len(m.codeEntries)-1 {
			m.codeCursor++
		}
	case "enter", "right", "l":
		if e, ok := m.currentEntry(); ok && e.Kind == git.EntryDir {
			m.codePath = e.Path
			return m, m.loadTreeCmd(m.ref, m.codePath)
		}
	case "backspace", "left", "h", "-":
		if m.codePath != "" {
			m.codePath = parentDir(m.codePath)
			return m, m.loadTreeCmd(m.ref, m.codePath)
		}
	}
	return m, nil
}

// handleHistoryKey moves the cursor in the commit list and pages the history
// forward (right / l) and backward (left / h).
func (m Model) handleHistoryKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "up", "k":
		if m.histCursor > 0 {
			m.histCursor--
		}
	case "down", "j":
		if m.histCursor < len(m.commits)-1 {
			m.histCursor++
		}
	case "right", "l":
		return m.nextHistPage()
	case "left", "h":
		return m.prevHistPage()
	}
	return m, nil
}

// nextHistPage loads the following History page, if there is one.
func (m Model) nextHistPage() (Model, tea.Cmd) {
	if m.histNextStart == "" {
		return m, nil
	}
	return m, m.loadLogCmd(m.ref, m.histNextStart, m.histPage+1)
}

// prevHistPage reloads the preceding History page from its recorded start.
func (m Model) prevHistPage() (Model, tea.Cmd) {
	if m.histPage == 0 {
		return m, nil
	}
	return m, m.loadLogCmd(m.ref, m.histPageStart[m.histPage-1], m.histPage-1)
}

// applyLog stores a freshly loaded History page, resetting the cursor to the
// top and recording the page's start commit so it can be returned to when
// paging backward.
func (m *Model) applyLog(msg logLoadedMsg) {
	m.commits, m.histErr = msg.commits, msg.err
	m.histCursor = 0
	m.histRef = msg.ref
	m.histPage = msg.page
	m.histNextStart = msg.nextStart
	for len(m.histPageStart) <= msg.page {
		m.histPageStart = append(m.histPageStart, "")
	}
	m.histPageStart[msg.page] = msg.start
}

// currentEntry returns the Code entry under the cursor.
func (m Model) currentEntry() (git.TreeEntry, bool) {
	if m.codeCursor < 0 || m.codeCursor >= len(m.codeEntries) {
		return git.TreeEntry{}, false
	}
	return m.codeEntries[m.codeCursor], true
}

// ensureTabLoaded returns a load command for the active tab if its data is not
// already loaded for the current revision, or nil if it is.
func (m Model) ensureTabLoaded() tea.Cmd {
	switch m.tab {
	case tabReadme:
		if m.readmeRef != m.ref {
			return m.loadReadmeCmd(m.ref)
		}
	case tabCode:
		if m.codeRef != codeKey(m.ref, m.codePath) {
			return m.loadTreeCmd(m.ref, m.codePath)
		}
	case tabHistory:
		if m.histRef != m.ref {
			return m.loadLogCmd(m.ref, m.ref, 0)
		}
	}
	return nil
}

// applyReadme stores a loaded README and renders it into the viewport.
func (m *Model) applyReadme(msg readmeLoadedMsg) {
	m.readmeRef = msg.ref
	m.readmeErr = msg.err
	m.readmeFound = msg.found
	m.readmeName = msg.name
	m.readmeRaw = msg.raw
	m.renderReadme()
}

// renderReadme (re)renders the cached README markdown into the viewport at the
// current width and background style. It is cheap to call on resize.
func (m *Model) renderReadme() {
	if m.readmeErr != nil {
		m.readme.SetContent(m.styles.dim.Render("Failed to load README:\n" + m.readmeErr.Error()))
		return
	}
	if !m.readmeFound {
		m.readme.SetContent(m.styles.dim.Render("This revision has no README."))
		return
	}

	rendered, err := renderMarkdown(m.readmeRaw, m.readmeWidth(), m.dark)
	if err != nil {
		m.readme.SetContent(m.styles.dim.Render("Failed to render README:\n" + err.Error()))
		return
	}
	m.readme.SetContent(strings.TrimRight(rendered, "\n"))
	m.readme.GotoTop()
}

// readmeWidth is the wrap width glamour renders the README at.
func (m Model) readmeWidth() int {
	w := m.width - 2
	if w < 1 {
		w = 1
	}
	return w
}

// layout recomputes the content region and resizes the README viewport. The
// README is re-rendered because its wrap width tracks the screen width.
func (m *Model) layout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	top := m.topView()
	// One blank line above and below the content, and a single footer line.
	ch := m.height - lipgloss.Height(top) - lipgloss.Height(m.footerView()) - 2
	if ch < 1 {
		ch = 1
	}
	m.contentH = ch
	m.readme.SetWidth(m.width)
	m.readme.SetHeight(ch)
	if m.readmeRef != "" {
		m.renderReadme()
	}
}

// renderMarkdown renders markdown to ANSI at the given wrap width, using the
// dark or light standard style. Images are not displayed; glamour renders them
// as their alt text and link.
func renderMarkdown(src string, width int, dark bool) (string, error) {
	style := "dark"
	if !dark {
		style = "light"
	}
	r, err := glamour.NewTermRenderer(
		glamour.WithStandardStyle(style),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return "", err
	}
	return r.Render(src)
}

// codeKey identifies a Code listing by revision and directory, so the cache
// knows when a reload is needed.
func codeKey(ref, dir string) string { return ref + "\x00" + dir }

// parentDir returns the parent of a slash path, or "" at the root.
func parentDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// shortHash is the abbreviated commit hash shown in the UI.
func shortHash(hash string) string {
	if len(hash) > 7 {
		return hash[:7]
	}
	return hash
}

// fmtSize renders a byte count compactly (e.g. "1.2K", "340B").
func fmtSize(n int64) string {
	switch {
	case n >= 1<<20:
		return fmt.Sprintf("%.1fM", float64(n)/(1<<20))
	case n >= 1<<10:
		return fmt.Sprintf("%.1fK", float64(n)/(1<<10))
	default:
		return fmt.Sprintf("%dB", n)
	}
}
