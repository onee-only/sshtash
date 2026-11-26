// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package detail implements the repository detail screen, shown when a
// repository is activated from the index. It is laid out as a header (name and
// description), a control row (revision picker and the revision's tip commit), a
// tab bar (README / Code / History, with README shown only when the revision
// has one), and the active tab's content below. The clone address is copied
// with a key binding rather than an on-screen button.
//
// Like the index screen it depends only on injected interfaces: an Opener that
// produces a Git reader for the selected repository (so the screen is testable
// with a fake and knows nothing about how repositories are opened) and the
// catalog metadata for the header.
//
// A selected revision is resolved to a commit hash once, when it is selected,
// and every tab then reads that commit. The screen therefore always shows one
// consistent snapshot, even while the branch moves underneath it; selecting
// the ref again picks up its new tip.
//
// Besides branches and tags, a single commit can be selected: from the History
// tab, or by typing a hash prefix in the ref picker. Every move to another
// revision is remembered on a back stack, and esc returns to the previous one
// as it was left (the same commit, tab, directory and History page); q leaves
// for the repository list directly.
package detail

import (
	"context"
	"errors"
	"strings"

	"charm.land/bubbles/v2/textinput"
	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/glamour"
	glamourstyles "github.com/charmbracelet/glamour/styles"

	"github.com/onee-only/sshtash/internal/frontend/util/highlight"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// logPageSize is how many commits the History tab shows per page.
const logPageSize = 50

// backLimit caps how many previous revisions the back stack remembers; the
// oldest are dropped first.
const backLimit = 100

// BackMsg is emitted when the user leaves the detail screen (q, or esc with
// no previous revision to return to). The parent returns to the repository
// index.
type BackMsg struct{}

// revState is a revision as the user left it, kept on the back stack: the
// selected ref and the commit it was pinned to, the active tab, the Code
// directory and entry under the cursor, and the History page and commit under
// the cursor.
type revState struct {
	ref        git.Ref
	rev        string // "" if the ref had not resolved yet
	tab        tab
	codePath   string
	codeEntry  string
	histPage   int
	histCommit string
	filePath   string // the open file, "" when none
	fileLine   int    // the open file's first visible line
}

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

// Model is the repository detail screen.
type Model struct {
	repo       metadata.Repo
	open       Opener
	git        Git // nil until the repository has been opened
	openErr    error
	remoteAddr string // clone address copied with "c"; "" when unknown
	dark       bool   // terminal background, selects the markdown style
	styles     styles

	req requests // latest request id of each kind

	// The selected revision. ref.Full identifies it; rev is the commit hash
	// it was pinned to when selected ("" while that resolution is pending).
	ref       git.Ref
	rev       string
	tipCommit *git.Commit
	tipErr    error
	noHead    bool  // HEAD does not lead to a commit (an empty repo or a dangling HEAD)
	headErr   error // HEAD could not be read at all

	tab tab

	// Ref picker (dropdown), shown over the content area while open.
	refsLoaded   bool
	refsErr      error
	branches     []git.Ref
	tags         []git.Ref
	picker       refPicker
	pickerOpen   bool
	pickerScroll int

	// Commit hash entry in the picker (":"): the input, whether it is open,
	// and the state of the last lookup.
	hashInput     textinput.Model
	hashTyping    bool
	hashResolving bool
	hashErr       error

	// Previous revisions, most recent last (see revState).
	back []revState

	// README tab: raw markdown, rendered into the viewport.
	readme      viewport.Model
	readmeRaw   string
	readmeName  string
	readmeRev   string // rev the README was loaded for ("" = not loaded)
	readmeFound bool
	readmeErr   error
	md          *glamour.TermRenderer // cached renderer for mdWidth/mdDark
	mdWidth     int
	mdDark      bool

	// Code tab: directory listing at codePath.
	codePath    string
	codeEntries []git.TreeEntry
	codeCursor  int
	codeScroll  int
	codeKey     string // codeKey(rev, dir) the listing was loaded for
	codeErr     error
	codeSelect  string // entry path to put the cursor on when the listing loads
	codeMissing string // path the revision lacks, shown as a note until the next key

	// History tab: one page of the commit log at a time, served by the
	// pinned revision's pager.
	pager       *historyPager
	commits     []git.Commit
	histCursor  int
	histScroll  int
	histRev     string // rev the page was loaded for ("" = not loaded)
	histErr     error
	pageSize    int // commits per page (logPageSize; overridable in tests)
	histPage    int // current page index (0-based)
	histHasNext bool
	histLoad    int    // page the next first load of the tab requests (a restored page)
	histSelect  string // commit hash to put the cursor on when the page loads

	// File view, opened from the Code tab (see file.go).
	file          fileState
	fileVP        viewport.Model
	highlightStop context.CancelFunc // cancels the running tokenisation (nil = none)

	width    int
	height   int
	contentH int // height available to the active tab's content
}

// New builds the detail screen for repo. The repository is opened through open
// when the screen initialises, off the UI goroutine. remoteAddr is the clone
// address the "c" binding copies, or "" when the transport has none. dark is
// the terminal background, which selects the README style.
func New(repo metadata.Repo, open Opener, remoteAddr string, dark bool) Model {
	return Model{
		repo:       repo,
		open:       open,
		remoteAddr: remoteAddr,
		dark:       dark,
		styles:     defaultStyles(),
		readme:     viewport.New(),
		fileVP:     viewport.New(),
		hashInput:  newHashInput(),
		pageSize:   logPageSize,
	}
}

// newHashInput builds the picker's commit hash input. Its cursor does not
// blink, so it needs no timer messages.
func newHashInput() textinput.Model {
	ti := textinput.New()
	ti.Prompt = ""
	ti.Placeholder = "commit hash"
	ti.CharLimit = 40
	ti.SetWidth(42)
	st := ti.Styles()
	st.Cursor.Blink = false
	ti.SetStyles(st)
	return ti
}

// SetDark records the terminal background so the README is rendered with a
// matching markdown style.
func (m *Model) SetDark(dark bool) {
	if m.dark == dark {
		return
	}
	m.dark = dark
	m.renderReadme(false)
	// Recolor the open file for the new background. The spans are unchanged,
	// so no re-tokenisation is needed.
	m.recolorFile()
	m.layoutFile(true)
}

// Init opens the repository. The ref lists and HEAD are loaded once it is
// open, and the default revision once HEAD resolves.
func (m *Model) Init() tea.Cmd {
	return m.openCmd()
}

// SetSize resizes the screen and recomputes the content region.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.layout()
	m.followCursors()
}

// Update handles messages for the detail screen. After every message the
// layout is recomputed (the header and footer can change height with state)
// and each list's scroll offset is adjusted to keep its cursor in view.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	m.layout()
	m.followCursors()
	return m, cmd
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case openedMsg:
		if msg.id != m.req.open {
			return m, nil
		}
		if msg.err != nil {
			m.openErr = msg.err
			return m, nil
		}
		m.git = msg.git
		return m, tea.Batch(m.loadHeadCmd(), m.loadRefsCmd())

	case headLoadedMsg:
		if msg.id != m.req.head {
			return m, nil
		}
		switch {
		case msg.err == nil:
			return m.selectRef(msg.ref)
		case errors.Is(msg.err, git.ErrNoHead):
			m.noHead = true
			return m.fallbackRef()
		default:
			m.headErr = msg.err
			return m, nil
		}

	case refsLoadedMsg:
		if msg.id != m.req.refs {
			return m, nil
		}
		m.refsLoaded = true
		m.branches, m.tags, m.refsErr = msg.branches, msg.tags, msg.err
		if m.pickerOpen {
			m.picker = newRefPicker(m.branches, m.tags, m.ref.Full)
		}
		return m.fallbackRef()

	case commitLoadedMsg:
		if msg.id != m.req.commit {
			return m, nil
		}
		if msg.err != nil {
			m.tipErr = msg.err
			return m, nil
		}
		m.tipCommit = msg.commit
		m.rev = msg.commit.Hash
		return m, m.loadPinned()

	case readmeLoadedMsg:
		if msg.id != m.req.readme {
			return m, nil
		}
		m.applyReadme(msg)
		// If this revision has no README, its tab disappears; leave it
		// for the Code tab if it was active.
		if !m.readmeFound && m.tab == tabReadme {
			return m.switchTab(tabCode)
		}
		return m, nil

	case treeLoadedMsg:
		if msg.id != m.req.tree {
			return m, nil
		}
		m.applyTree(msg)
		return m, nil

	case fileLoadedMsg:
		if msg.id != m.req.file {
			return m, nil
		}
		return m.applyFile(msg)

	case fileHighlightedMsg:
		if msg.id != m.req.highlight {
			return m, nil
		}
		return m.applyHighlight(msg)

	case logLoadedMsg:
		if msg.id != m.req.log {
			return m, nil
		}
		m.applyLog(msg)
		return m, nil

	case hashResolvedMsg:
		if msg.id != m.req.hash {
			return m, nil
		}
		m.hashResolving = false
		if msg.err != nil {
			m.hashErr = msg.err
			return m, nil
		}
		m = m.closePicker()
		return m.jumpTo(git.CommitRef(msg.commit.Hash))

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	return m, nil
}

// fallbackRef selects the first branch (or, without branches, the first tag)
// when HEAD does not resolve but the repository has refs (HEAD names a branch
// that was never created, for example), so the screen still has something to
// show.
func (m Model) fallbackRef() (Model, tea.Cmd) {
	if !m.noHead || m.ref.Full != "" {
		return m, nil
	}
	switch {
	case len(m.branches) > 0:
		return m.selectRef(m.branches[0])
	case len(m.tags) > 0:
		return m.selectRef(m.tags[0])
	}
	return m, nil
}

// uninitialized reports whether the repository has nothing to browse: HEAD
// leads to no commit and there are no branches or tags to fall back to. The
// screen then shows a notice in place of everything below the description.
func (m Model) uninitialized() bool {
	return m.git != nil && m.noHead && m.ref.Full == "" &&
		m.refsLoaded && m.refsErr == nil && len(m.branches) == 0 && len(m.tags) == 0
}

// handleKey routes a key press, first to the picker when it is open, then to
// screen-level shortcuts, then to the active tab's content.
func (m Model) handleKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	m.codeMissing = "" // a note on a missing path lasts until the next key
	if m.pickerOpen {
		return m.handlePickerKey(msg)
	}

	switch msg.String() {
	case "q":
		m.stopHighlight()
		return m, leave
	case "esc":
		if m.file.path != "" {
			return m.closeFile()
		}
		if len(m.back) > 0 {
			return m.goBack()
		}
		m.stopHighlight()
		return m, leave
	case "c":
		return m.copyRemote()
	}
	if m.git == nil || m.uninitialized() {
		return m, nil // still opening, failed to open, or nothing to browse
	}

	if m.file.path != "" {
		if msg.String() == "b" {
			return m.openPicker()
		}
		return m.handleFileKey(msg)
	}

	switch msg.String() {
	case "tab":
		return m.cycleTab(1)
	case "shift+tab":
		return m.cycleTab(-1)
	case "b":
		return m.openPicker()
	}
	if m.rev == "" {
		return m, nil // no revision to browse yet
	}
	return m.handleContentKey(msg)
}

// leave asks the parent to return to the repository list.
func leave() tea.Msg { return BackMsg{} }

// handlePickerKey handles keys while the ref dropdown is open.
func (m Model) handlePickerKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.hashTyping {
		return m.handleHashKey(msg)
	}
	switch msg.String() {
	case "q":
		m.stopHighlight()
		return m.closePicker(), leave
	case "esc", "b":
		return m.closePicker(), nil
	case "up", "k":
		m.picker = m.picker.move(-1)
		return m, nil
	case "down", "j":
		m.picker = m.picker.move(1)
		return m, nil
	case ":":
		m.hashTyping = true
		m.hashErr = nil
		m.hashInput.SetValue("")
		return m, m.hashInput.Focus()
	case "enter", "space":
		ref, ok := m.picker.selected()
		m = m.closePicker()
		if ok {
			return m.jumpTo(ref)
		}
		return m, nil
	}
	return m, nil
}

// handleHashKey handles keys while a commit hash is being typed in the
// picker: enter looks it up, esc returns to the ref list, and everything else
// edits the input.
func (m Model) handleHashKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "esc":
		m = m.stopHashInput()
		return m, nil
	case "enter":
		if m.hashResolving {
			return m, nil
		}
		m.hashResolving, m.hashErr = true, nil
		return m, m.resolveHashCmd(strings.TrimSpace(m.hashInput.Value()))
	}
	var cmd tea.Cmd
	m.hashInput, cmd = m.hashInput.Update(msg)
	return m, cmd
}

// openPicker builds and opens the ref dropdown, seeded on the current ref.
func (m Model) openPicker() (Model, tea.Cmd) {
	m.picker = newRefPicker(m.branches, m.tags, m.ref.Full)
	m.pickerOpen = true
	m.pickerScroll = 0
	return m, nil
}

// closePicker closes the dropdown, abandoning any hash being typed or looked
// up.
func (m Model) closePicker() Model {
	m.pickerOpen = false
	return m.stopHashInput()
}

// stopHashInput closes the picker's hash input. A lookup still in flight is
// dropped when it arrives.
func (m Model) stopHashInput() Model {
	m.hashTyping, m.hashResolving, m.hashErr = false, false, nil
	m.hashInput.Blur()
	m.req.hash = 0
	return m
}

// jumpTo moves to another revision, remembering the current one on the back
// stack so esc can return to it. Choosing the ref already shown re-resolves it
// (picking up a moved branch) without adding to the stack.
func (m Model) jumpTo(ref git.Ref) (Model, tea.Cmd) {
	if m.ref.Full != "" && ref.Full != m.ref.Full {
		if len(m.back) == backLimit {
			m.back = append(m.back[:0:0], m.back[1:]...)
		}
		m.back = append(m.back, m.snapshot())
	}
	return m.selectRef(ref)
}

// snapshot records the current revision as the user is leaving it.
func (m Model) snapshot() revState {
	s := revState{ref: m.ref, rev: m.rev, tab: m.tab, codePath: m.codePath}
	if m.codeKey == codeKey(m.rev, m.codePath) {
		if e, ok := m.currentEntry(); ok {
			s.codeEntry = e.Path
		}
	}
	if m.histRev == m.rev && m.histCursor < len(m.commits) {
		s.histPage = m.histPage
		s.histCommit = m.commits[m.histCursor].Hash
	}
	if m.file.path != "" {
		s.filePath = m.file.path
		if m.fileLoaded() {
			s.fileLine = m.fileVP.YOffset()
		}
	}
	return s
}

// goBack returns to the most recent revision on the back stack, pinned to the
// same commit it showed (even if its branch has moved since) and with its tab,
// Code directory and History page restored once they load.
func (m Model) goBack() (Model, tea.Cmd) {
	s := m.back[len(m.back)-1]
	m.back = m.back[:len(m.back)-1]

	pin := s.rev
	if pin == "" {
		pin = s.ref.Full
	}
	m, cmd := m.pin(s.ref, pin)
	m.tab = s.tab
	m.codePath, m.codeSelect = s.codePath, s.codeEntry
	m.histLoad, m.histSelect = s.histPage, s.histCommit
	m.file = fileState{path: s.filePath, restore: s.fileLine}
	return m, cmd
}

// selectRef makes ref the active revision and resolves it to the commit it
// points at now; the tabs load once that commit is known (see loadPinned).
// Selecting the current ref again re-resolves it, picking up a moved branch.
func (m Model) selectRef(ref git.Ref) (Model, tea.Cmd) {
	return m.pin(ref, ref.Full)
}

// pin makes ref the active revision, resolving rev (its full name, or the
// commit it was pinned to before) to the commit every tab then reads.
func (m Model) pin(ref git.Ref, rev string) (Model, tea.Cmd) {
	if ref.Full != m.ref.Full {
		// A new ref starts at the root, unless a file is open: that
		// stays open, if the new revision has it.
		m.codePath, m.codeSelect = "", ""
		if m.file.path != "" {
			m.codePath = parentDir(m.file.path)
		}
	}
	m.stopHighlight()
	m.file.key, m.file.restore = "", 0
	m.file.spans, m.file.colored = nil, nil
	m.histLoad, m.histSelect = 0, ""
	m.ref = ref
	m.rev = ""
	m.tipCommit, m.tipErr = nil, nil
	// Replies still in flight were requested for the previous revision.
	m.req.readme, m.req.tree, m.req.log, m.req.file, m.req.highlight = 0, 0, 0, 0, 0
	return m, m.resolveCmd(rev)
}

// loadPinned starts the loads for a freshly pinned revision: the README (so
// the tab bar knows whether to offer it) and the active tab's content.
func (m *Model) loadPinned() tea.Cmd {
	var cmds []tea.Cmd
	if m.tab != tabReadme && m.readmeRev != m.rev {
		cmds = append(cmds, m.loadReadmeCmd())
	}
	cmds = append(cmds, m.ensureTabLoaded())
	return tea.Batch(cmds...)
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

// showReadme reports whether the README tab is offered. It is hidden only once
// a load has confirmed the pinned revision has no README, so the default
// README tab does not flicker away while it loads.
func (m Model) showReadme() bool {
	return m.readmeRev != m.rev || m.rev == "" || m.readmeFound
}

// visibleTabs is the ordered list of tabs to show. README is dropped when the
// revision has no README.
func (m Model) visibleTabs() []tab {
	if m.showReadme() {
		return []tab{tabReadme, tabCode, tabHistory}
	}
	return []tab{tabCode, tabHistory}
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
// directories. Leaving a directory puts the cursor back on it in the parent.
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
	case "enter", "space", "right", "l":
		e, ok := m.currentEntry()
		switch {
		case !ok:
		case e.Kind == git.EntryDir:
			m.codePath, m.codeSelect = e.Path, ""
			return m, m.ensureTabLoaded()
		default:
			return m.openFile(e.Path)
		}
	case "backspace", "left", "h", "-":
		if m.codePath != "" {
			m.codeSelect = m.codePath
			m.codePath = parentDir(m.codePath)
			return m, m.ensureTabLoaded()
		}
	}
	return m, nil
}

// handleHistoryKey moves the cursor in the commit list, pages the history
// forward (right / l) and backward (left / h), and opens the commit under the
// cursor in the Code tab (enter / space).
func (m Model) handleHistoryKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch msg.String() {
	case "enter", "space":
		if m.histRev != m.rev || m.histCursor >= len(m.commits) {
			return m, nil
		}
		hash := m.commits[m.histCursor].Hash
		if hash == m.rev {
			return m, nil // already showing this commit
		}
		m, cmd := m.jumpTo(git.CommitRef(hash))
		m.tab = tabCode
		return m, cmd
	case "up", "k":
		if m.histCursor > 0 {
			m.histCursor--
		}
	case "down", "j":
		if m.histCursor < len(m.commits)-1 {
			m.histCursor++
		}
	case "right", "l":
		if m.histHasNext {
			return m, m.loadLogCmd(m.histPage + 1)
		}
	case "left", "h":
		if m.histPage > 0 {
			return m, m.loadLogCmd(m.histPage - 1)
		}
	}
	return m, nil
}

// multiPage reports whether the history spans more than one page.
func (m Model) multiPage() bool {
	return m.histPage > 0 || m.histHasNext
}

// ensureTabLoaded returns a load command for the active tab if its data is not
// already loaded for the pinned revision, or nil if it is (or nothing is
// pinned yet).
func (m *Model) ensureTabLoaded() tea.Cmd {
	if m.rev == "" {
		return nil
	}
	if m.file.path != "" {
		if !m.fileLoaded() {
			return m.loadFileCmd()
		}
		return nil
	}
	switch m.tab {
	case tabReadme:
		if m.readmeRev != m.rev {
			return m.loadReadmeCmd()
		}
	case tabCode:
		if m.codeKey != codeKey(m.rev, m.codePath) {
			return m.loadTreeCmd(m.codePath)
		}
	case tabHistory:
		if m.histRev != m.rev {
			return m.loadLogCmd(m.histLoad)
		}
	}
	return nil
}

// applyTree stores a loaded directory listing, placing the cursor on the
// entry requested by codeSelect (the directory just left) or at the top.
//
// A listing of an ancestor in place of a missing directory moves the Code tab
// there, with the cursor on the way to the missing one and a note saying so.
func (m *Model) applyTree(msg treeLoadedMsg) {
	m.codeEntries, m.codeErr = msg.entries, msg.err
	if msg.missing != "" {
		m.codePath, m.codeMissing = msg.dir, msg.missing
		m.codeSelect = childOn(msg.dir, msg.missing)
	}
	m.codeKey = codeKey(msg.rev, msg.dir)
	m.codeCursor, m.codeScroll = 0, 0
	for i, e := range m.codeEntries {
		if e.Path == m.codeSelect {
			m.codeCursor = i
			break
		}
	}
	m.codeSelect = ""
}

// applyLog stores a freshly loaded History page, placing the cursor on the
// commit requested by histSelect (when returning to a revision) or at the top.
func (m *Model) applyLog(msg logLoadedMsg) {
	m.commits, m.histErr = msg.commits, msg.err
	m.histCursor, m.histScroll = 0, 0
	m.histRev = msg.rev
	m.histPage = msg.page
	m.histHasNext = msg.hasNext
	for i, c := range m.commits {
		if c.Hash == m.histSelect {
			m.histCursor = i
			break
		}
	}
	m.histLoad, m.histSelect = 0, ""
}

// currentEntry returns the Code entry under the cursor.
func (m Model) currentEntry() (git.TreeEntry, bool) {
	if m.codeCursor < 0 || m.codeCursor >= len(m.codeEntries) {
		return git.TreeEntry{}, false
	}
	return m.codeEntries[m.codeCursor], true
}

// applyReadme stores a loaded README and renders it into the viewport,
// scrolled to the top.
func (m *Model) applyReadme(msg readmeLoadedMsg) {
	m.readmeRev = msg.rev
	m.readmeErr = msg.err
	m.readmeFound = msg.found
	m.readmeName = msg.name
	m.readmeRaw = msg.raw
	m.renderReadme(true)
}

// renderReadme (re)renders the cached README markdown into the viewport at the
// current width and background style. With reset the viewport scrolls to the
// top (new content); otherwise the reader keeps their place, proportionally,
// as the text re-wraps.
func (m *Model) renderReadme(reset bool) {
	if m.readmeRev == "" {
		return
	}
	content := m.readmeContent()

	frac := 0.0
	if total := m.readme.TotalLineCount(); total > 0 {
		frac = float64(m.readme.YOffset()) / float64(total)
	}
	m.readme.SetContent(content)
	if reset {
		m.readme.GotoTop()
	} else {
		m.readme.SetYOffset(int(frac * float64(m.readme.TotalLineCount())))
	}
}

// readmeContent renders the README (or its error) for the viewport.
func (m *Model) readmeContent() string {
	switch {
	case errors.Is(m.readmeErr, git.ErrTooLarge):
		return m.styles.dim.Render(m.readmeName + " is too large to display (over 1 MiB).")
	case m.readmeErr != nil:
		return m.styles.dim.Render("Failed to load README:\n" + m.readmeErr.Error())
	case !m.readmeFound:
		return m.styles.dim.Render("This revision has no README.")
	}

	r, err := m.markdownRenderer()
	if err == nil {
		var rendered string
		if rendered, err = r.Render(m.readmeRaw); err == nil {
			return strings.TrimRight(rendered, "\n")
		}
	}
	return m.styles.dim.Render("Failed to render README:\n" + err.Error())
}

// markdownRenderer returns a glamour renderer for the current width and
// background, reusing the cached one when neither has changed. Images are not
// displayed; glamour renders them as their alt text and link.
func (m *Model) markdownRenderer() (*glamour.TermRenderer, error) {
	width := max(m.width-2, 1)
	if m.md != nil && m.mdWidth == width && m.mdDark == m.dark {
		return m.md, nil
	}
	// Point glamour at our shared palette by name instead of letting it
	// register its own under the fixed "charm" name, which it does only once
	// per process (so the first background rendered would win for every later
	// session) and which the file view needs to match.
	cfg := glamourstyles.LightStyleConfig
	if m.dark {
		cfg = glamourstyles.DarkStyleConfig
	}
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = highlight.StyleName(m.dark)
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithWordWrap(width),
	)
	if err != nil {
		return nil, err
	}
	m.md, m.mdWidth, m.mdDark = r, width, m.dark
	return r, nil
}

// layout recomputes the content region and resizes the README viewport,
// re-rendering the README only if its wrap width changed.
func (m *Model) layout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	// One blank line above and below the content, and the footer.
	ch := m.height - lipgloss.Height(m.topView()) - lipgloss.Height(m.footerView()) - 2
	m.contentH = max(ch, 1)
	m.readme.SetWidth(m.width)
	m.readme.SetHeight(m.contentH)
	if m.md != nil && m.mdWidth != max(m.width-2, 1) {
		m.renderReadme(false)
	}
	m.layoutFile(false)
}

// followCursors adjusts each list's scroll offset so its cursor (and, in
// History, the expanded body under it) is in view. The offsets are kept as
// state so the list only scrolls when the cursor would leave the window,
// rather than being recomputed from the cursor on every frame.
func (m *Model) followCursors() {
	if lines, start, end := m.codeLines(); lines != nil {
		m.codeScroll = follow(m.codeScroll, start, end, len(lines), m.codeListHeight())
	}
	if lines, start, end := m.historyLines(); lines != nil {
		m.histScroll = follow(m.histScroll, start, end, len(lines), m.historyListHeight())
	}
	if m.pickerOpen {
		lines, cursor := m.picker.lines(m.styles)
		m.pickerScroll = follow(m.pickerScroll, cursor, cursor, len(lines), m.pickerListHeight())
	}
}

// follow returns the scroll offset for a window of height lines over total
// lines, moved as little as possible from offset so that lines start..end are
// visible. A block taller than the window shows its top.
func follow(offset, start, end, total, height int) int {
	height = max(height, 1)
	end = min(end, start+height-1)
	if start < offset {
		offset = start
	}
	if end >= offset+height {
		offset = end - height + 1
	}
	return max(min(offset, total-height), 0)
}

// codeKey identifies a Code listing by revision and directory, so the cache
// knows when a reload is needed.
func codeKey(rev, dir string) string { return rev + "\x00" + dir }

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
