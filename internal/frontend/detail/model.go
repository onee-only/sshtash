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
// revision is remembered on a back stack, and esc (or q) returns to the
// previous one as it was left (the same commit, tab, directory and History
// page).
package detail

import (
	"context"
	"errors"
	"slices"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/picker"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// logPageSize is how many commits the History tab shows per page.
const logPageSize = 50

// backLimit caps how many previous revisions the back stack remembers; the
// oldest are dropped first.
const backLimit = 100

// BackMsg is emitted when the user leaves the detail screen (esc or q with
// nothing left to go back from). The parent returns to the repository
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
	file       file.Place // the open file, if any, as it was left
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
	// ctx is the screen's: every load and background job runs in it, so
	// they all stop when the session ends or the user leaves (stop).
	ctx  context.Context
	stop context.CancelFunc

	repo       metadata.Repo
	open       Opener
	git        Git // nil until the repository has been opened
	openErr    error
	remoteAddr string // clone address copied with "c"; "" when unknown
	dark       bool   // terminal background, selects the Markdown and highlight styles
	styles     styles
	closed     bool // the user left the screen; no more background work starts
	helpOpen   bool // show every key hint, not only those that fit one line

	req requests // latest request id of each kind

	// The selected revision. ref.Full identifies it; rev is the commit hash
	// it was pinned to when selected ("" while that resolution is pending).
	ref       git.Ref
	rev       string
	tipCommit *git.Commit
	tipErr    error
	headRef   git.Ref // the ref HEAD names, once read
	noHead    bool    // HEAD does not lead to a commit (an empty repo or a dangling HEAD)
	headErr   error   // HEAD could not be read at all

	tab tab

	// The repository's branches and tags, and the picker that lists them,
	// shown over the content area while open.
	refsLoaded bool
	refsErr    error
	branches   []git.Ref
	tags       []git.Ref
	picker     picker.Model
	pickerBase bool // the picker chooses the diff's base rather than a revision

	// Previous revisions, most recent last (see revState).
	back []revState

	// README tab: raw Markdown, rendered in the background (see markdown.go)
	// into readmeLines. The viewport holds the same lines, for scrolling.
	readme      viewport.Model
	readmeLines []string
	readmeRaw   string
	readmeName  string
	readmeRev   string // rev the README was loaded for ("" = not loaded)
	readmeFound bool
	readmeErr   error
	readmeKey   renderKey // what the viewport shows
	readmeDoing renderKey // the render in flight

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
	pager       *browse.Pager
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

	// File view, opened from the Code tab in its place.
	file       file.Model
	fileNotice string // a note on the path line (or the diff's) until the next key

	// Diff view, opened over the rest.
	diff diff.Model

	width     int
	height    int
	contentH  int    // height available to the active tab's content
	header    string // headerView rendered for headerFor
	headerFor int    // the width header was rendered at (0 = not yet)
}

// New builds the detail screen for repo, in the session's ctx. The repository
// is opened through open when the screen initialises, off the UI goroutine.
// remoteAddr is the clone address the "c" binding copies, or "" when the
// transport has none. dark is the terminal background as known so far; a
// later tea.BackgroundColorMsg updates it.
func New(ctx context.Context, repo metadata.Repo, open Opener, remoteAddr string, dark bool) Model {
	ctx, stop := context.WithCancel(ctx)
	return Model{
		ctx:        ctx,
		stop:       stop,
		repo:       repo,
		open:       open,
		remoteAddr: remoteAddr,
		dark:       dark,
		styles:     defaultStyles(),
		readme:     viewport.New(),
		file:       file.New(ctx, defaultStyles().file).SetDark(dark),
		diff:       diff.New(ctx, defaultStyles().diff),
		picker:     picker.New(ctx, defaultStyles().picker),
		pageSize:   logPageSize,
	}
}

// Init opens the repository. The ref lists and HEAD are loaded once it is
// open, and the default revision once HEAD resolves.
func (m *Model) Init() tea.Cmd {
	return m.openCmd()
}

// SetSize sets the screen's size before Init. Later resizes arrive as
// tea.WindowSizeMsg, through Update, which also re-renders what depends on
// the width.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.layout()
	m.followCursors()
}

// Update handles messages for the detail screen. After every message the
// layout is recomputed (the control row and the bar under it can change
// height with state), each list's scroll offset is adjusted to keep its
// cursor in view, and the background renders the new state needs are
// started.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	m.layout()
	m.followCursors()
	return m, tea.Batch(cmd, m.renderCmds())
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		m.width, m.height = msg.Width, msg.Height
		return m, nil

	case tea.BackgroundColorMsg:
		m.dark = msg.IsDark()
		m.file = m.file.SetDark(m.dark)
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
			m.headRef = msg.ref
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
		if m.picker.IsOpen() {
			m.picker = m.picker.SetRefs(m.branches, m.tags, true, m.refsErr)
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
		if msg.id != m.req.rev.readme {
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
		if msg.id != m.req.rev.tree {
			return m, nil
		}
		m.applyTree(msg)
		return m, nil

	case file.CloseMsg:
		if msg.Path != m.file.Path() {
			return m, nil
		}
		return m.closeFile()

	case file.MissingMsg:
		if msg.Path != m.file.Path() {
			return m, nil
		}
		m, cmd := m.leaveFile(msg.Dir, childOn(msg.Dir, msg.Path))
		m.codeMissing = msg.Path
		return m, cmd

	case file.DiffMsg:
		return m.openDiff(msg.Commit, msg.Path)

	case file.JumpMsg:
		m, cmd := m.jumpTo(git.CommitRef(msg.Commit))
		m.file = m.file.Restore(msg.Offset)
		return m, cmd

	case file.NoticeMsg:
		m.fileNotice = msg.Text
		return m, nil

	case diff.CompareMsg:
		return m.openComparePicker()

	case diff.NoticeMsg:
		m.fileNotice = msg.Text
		return m, nil

	case readmeRenderedMsg:
		m.applyReadmeRender(msg)
		return m, nil

	case logLoadedMsg:
		if msg.id != m.req.rev.log {
			return m, nil
		}
		m.applyLog(msg)
		return m, nil

	case picker.PickedMsg:
		base := m.pickerBase
		m.pickerBase = false
		if base {
			var cmd tea.Cmd
			m.diff, cmd = m.diff.CompareWith(msg.Ref)
			return m, cmd
		}
		return m.jumpTo(msg.Ref)

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	// The rest is the components': pastes into the picker's hash box or
	// the file's find, and the replies to their jobs.
	var pick, dif, fil tea.Cmd
	m.picker, pick = m.picker.Update(msg)
	m.diff, dif = m.diff.Update(msg)
	m.file, fil = m.file.Update(msg)
	return m, tea.Batch(pick, dif, fil)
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
	// Notes on a missing path or a file without blame last until the next
	// key.
	m.codeMissing, m.fileNotice = "", ""
	if m.picker.IsOpen() {
		var cmd tea.Cmd
		m.picker, cmd = m.picker.Update(msg)
		return m, cmd
	}
	if m.file.Finding() {
		return m.updateFile(msg)
	}

	switch msg.String() {
	case "esc", "q": // a step back, the same with either
		if m.diff.IsOpen() {
			var cmd tea.Cmd
			m.diff, cmd = m.diff.Update(msg)
			return m, cmd
		}
		if m.file.IsOpen() {
			return m.updateFile(msg)
		}
		if len(m.back) > 0 {
			return m.goBack()
		}
		return m.leave()
	case "c":
		return m.copyRemote()
	case "?":
		m.helpOpen = !m.helpOpen
		return m, nil
	}
	if m.git == nil || m.uninitialized() {
		return m, nil // still opening, failed to open, or nothing to browse
	}

	if m.diff.IsOpen() {
		var cmd tea.Cmd
		m.diff, cmd = m.diff.Update(msg)
		return m, cmd
	}
	if m.file.IsOpen() {
		if msg.String() == "b" {
			return m.openPicker()
		}
		return m.updateFile(msg)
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

// updateFile hands msg to the file view.
func (m Model) updateFile(msg tea.Msg) (Model, tea.Cmd) {
	var cmd tea.Cmd
	m.file, cmd = m.file.Update(msg)
	return m, cmd
}

// openEntry shows the file of a Code entry listed for the pinned revision,
// which spares loading it a directory listing.
func (m Model) openEntry(e git.TreeEntry) (Model, tea.Cmd) {
	m.file = m.file.OpenEntry(e, m.rev)
	return m, m.ensureTabLoaded()
}

// closeFile leaves the file view for the Code tab, listing the file's
// directory with the cursor on the file.
func (m Model) closeFile() (Model, tea.Cmd) {
	p := m.file.Path()
	return m.leaveFile(browse.ParentDir(p), p)
}

// leaveFile closes the file view for the Code tab, listing dir with the cursor
// on the entry at selected, using the listing already loaded when it is the
// right one.
func (m Model) leaveFile(dir, selected string) (Model, tea.Cmd) {
	m.file = m.file.Close()
	m.tab = tabCode
	m.codePath, m.codeSelect = dir, selected
	if m.codeKey == codeKey(m.rev, dir) {
		if i := entryIndex(m.codeEntries, selected); i >= 0 {
			m.codeCursor = i
		}
		m.codeSelect = ""
	}
	return m, m.ensureTabLoaded()
}

// childOn returns the entry directly under dir on the way to p, so the Code
// cursor lands on the part of a missing path that still exists.
func childOn(dir, p string) string {
	rest := p
	if dir != "" {
		rest = strings.TrimPrefix(p, dir+"/")
	}
	first, _, _ := strings.Cut(rest, "/")
	if dir == "" {
		return first
	}
	return dir + "/" + first
}

// leave asks the parent to return to the repository list, stopping the
// screen's background work: whatever is still loading gives up.
func (m Model) leave() (Model, tea.Cmd) {
	m.file = m.file.Close()
	m.diff = m.diff.Close()
	m.closePager()
	if m.stop != nil {
		m.stop()
	}
	m.closed = true
	return m, func() tea.Msg { return BackMsg{} }
}

// openPicker opens the ref picker to move to another revision, seeded on
// the current ref.
func (m Model) openPicker() (Model, tea.Cmd) {
	m.pickerBase = false
	m.picker = m.picker.Open(m.pickerOptions(m.ref.Full, ""))
	return m, nil
}

// openComparePicker opens the ref picker to choose what the open diff's
// commit is compared against, seeded on the current base, else on HEAD's
// ref (most often the default branch).
func (m Model) openComparePicker() (Model, tea.Cmd) {
	seed := m.diff.Base().Full
	if seed == "" {
		seed = m.headRef.Full
	}
	m.pickerBase = true
	m.picker = m.picker.Open(m.pickerOptions(seed, "Compare "+git.ShortHash(m.diff.Commit())+" against"))
	return m, nil
}

// pickerOptions opens the picker on the refs listed so far.
func (m Model) pickerOptions(seed, title string) picker.Options {
	return picker.Options{
		Branches: m.branches, Tags: m.tags, Loaded: m.refsLoaded, Err: m.refsErr,
		Seed: seed, Title: title, Resolve: m.git.ResolveCommit,
	}
}

// openDiff opens the diff of commit, on the file at focus if it changed it.
func (m Model) openDiff(commit, focus string) (Model, tea.Cmd) {
	tip := ""
	if commit == m.rev && m.ref.Kind != git.RefCommit {
		tip = m.ref.Name
	}
	var cmd tea.Cmd
	m.diff, cmd = m.diff.Open(m.git, commit, focus, tip)
	return m, cmd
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
	s.file = m.file.Place()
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
	m.file = m.file.Resume(s.file)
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
		if m.file.IsOpen() {
			m.codePath = browse.ParentDir(m.file.Path())
		}
	}
	m.file = m.file.Unload()
	m.histLoad, m.histSelect = 0, ""
	m.ref = ref
	m.rev = ""
	m.tipCommit, m.tipErr = nil, nil
	// Replies still in flight were requested for the previous revision.
	m.req.rev = revRequests{}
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
			return m.openEntry(e)
		}
	case "d":
		return m.openDiff(m.rev, "")
	case "backspace", "left", "h", "-":
		if m.codePath != "" {
			m.codeSelect = m.codePath
			m.codePath = browse.ParentDir(m.codePath)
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
	case "d":
		if m.histRev == m.rev && m.histCursor < len(m.commits) {
			return m.openDiff(m.commits[m.histCursor].Hash, "")
		}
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
	if m.file.IsOpen() {
		var cmd tea.Cmd
		m.file, cmd = m.file.Load(m.git, m.rev)
		return cmd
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
	m.codeCursor, m.codeScroll = max(entryIndex(m.codeEntries, m.codeSelect), 0), 0
	m.codeSelect = ""
}

// entryIndex is the index of the entry at path p, or -1.
func entryIndex(entries []git.TreeEntry, p string) int {
	return slices.IndexFunc(entries, func(e git.TreeEntry) bool { return e.Path == p })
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

// layout recomputes the content region and resizes the viewports. It
// measures the short rows above and below the content by rendering them, but
// renders the header (whose description wraps) only when the width changes.
func (m *Model) layout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	if m.headerFor != m.width {
		m.header, m.headerFor = m.renderHeader(), m.width
	}
	top := lipgloss.Height(m.header) + 2 + lipgloss.Height(m.controlRow()) + lipgloss.Height(m.tabBarOrFile())
	// One blank line above and below the content, and the footer.
	m.contentH = max(m.height-top-lipgloss.Height(m.footerView())-2, 1)
	m.readme.SetWidth(m.width)
	m.readme.SetHeight(m.contentH)
	m.file = m.file.SetSize(m.maxWidth(), m.contentH)
	m.diff = m.diff.SetSize(m.maxWidth(), m.contentH)
}

// followCursors adjusts each list's scroll offset so its cursor (and, in
// History, the expanded body under it) is in view. The offsets are kept as
// state so the list only scrolls when the cursor would leave the window,
// rather than being recomputed from the cursor on every frame. Only line
// counts are needed, so no row is rendered.
func (m *Model) followCursors() {
	if m.codeListed() {
		m.codeScroll = widget.Follow(m.codeScroll, m.codeCursor, m.codeCursor, len(m.codeEntries), m.codeListHeight())
	}
	if m.historyListed() {
		start, end, total := m.historySpan()
		m.histScroll = widget.Follow(m.histScroll, start, end, total, m.historyListHeight())
	}
	m.picker = m.picker.SetHeight(m.contentH)
}

// codeKey identifies a Code listing by revision and directory, so the cache
// knows when a reload is needed.
func codeKey(rev, dir string) string { return rev + "\x00" + dir }
