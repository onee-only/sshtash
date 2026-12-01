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

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/components/footer"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/manage"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/picker"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/readme"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// backLimit caps how many previous revisions the back stack remembers; the
// oldest are dropped first.
const backLimit = 100

// BackMsg is emitted when the user leaves the detail screen (esc or q with
// nothing left to go back from). The parent returns to the repository
// index.
type BackMsg struct{}

// UpdatedMsg is emitted when the repository was saved as Repo on the
// Manage tab, renamed perhaps. The parent may give the screen another
// clone address (SetRemoteAddr).
type UpdatedMsg struct{ Repo metadata.Repo }

// DeletedMsg is emitted when the repository was deleted on the Manage
// tab, and the screen left. The parent returns to the repository index. Err,
// if not nil, says what went wrong after the repository left the catalog
// (repos.ErrStorageLeft).
type DeletedMsg struct {
	Repo metadata.Repo
	Err  error
}

// revState is a revision as the user left it, kept on the back stack: the
// selected ref and the commit it was pinned to, the active tab, the Code
// directory and entry under the cursor, and the History page and commit under
// the cursor.
type revState struct {
	ref     git.Ref
	rev     string // "" if the ref had not resolved yet
	tab     tab
	code    code.Place
	history history.Place
	file    file.Place // the open file, if any, as it was left
}

// tab identifies which content tab is active.
type tab int

const (
	tabReadme tab = iota
	tabCode
	tabHistory
	tabManage
)

// label is the tab t's display name.
func (m Model) label(t tab) string {
	if i := int(t - tabPlugin); t >= tabPlugin && i < len(m.plugins) {
		return m.plugins[i].tab.Title()
	}
	switch t {
	case tabCode:
		return "Code"
	case tabHistory:
		return "History"
	case tabManage:
		return "Manage"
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
	closed     bool         // the user left the screen; no more background work starts
	footer     footer.Model // the key hints, folded behind "? more" or expanded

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

	// README tab: the revision's README, rendered.
	readme readme.Model

	// Code tab: a directory of the pinned revision's tree.
	code code.Model

	// History tab: the pinned revision's commit log, a page at a time.
	history history.Model

	// File view, opened from the Code tab in its place.
	file       file.Model
	fileNotice string // a note on the path line (or the diff's) until the next key

	// Diff view, opened over the rest.
	diff diff.Model

	// Manage tab: the repository's name and description, and deleting it.
	manage manage.Model

	// Where an address has the screen open, as far as it is not there yet
	// (see WithTarget), and a note on the control row, until the next key.
	goal   goal
	notice string

	// The plugins' tabs, between History and Manage (see WithTabs).
	plugins []pluginTab
	// The plugins' notes of the repository, by its name (see WithLabels).
	labels    LabelMaker
	relabeled Relabeled // nil if they do not change
	viewer    api.Viewer
	notes     []string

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
		readme:     readme.New(ctx, defaultStyles().readme).SetDark(dark),
		file:       file.New(ctx, defaultStyles().file).SetDark(dark),
		diff:       diff.New(ctx, defaultStyles().diff),
		picker:     picker.New(ctx, defaultStyles().picker),
		history:    history.New(ctx, defaultStyles().history),
		code:       code.New(ctx, defaultStyles().code),
		manage:     manage.New(ctx, defaultStyles().manage, nil, repo),
		footer:     footer.New(defaultStyles().keys),
	}
}

// WithEditor offers the Manage tab, saving and deleting through editor; a
// nil editor leaves it out.
func (m Model) WithEditor(editor manage.Editor) Model {
	m.manage = manage.New(m.ctx, m.styles.manage, editor, m.repo).SetWidth(m.maxWidth()).SetHeight(max(m.contentH, 1))
	return m
}

// SetRemoteAddr sets the clone address the "c" binding copies, as after a
// rename.
func (m Model) SetRemoteAddr(addr string) Model {
	m.remoteAddr = addr
	return m
}

// Init opens the repository, starts the plugins' tabs, and reads their
// settings. The ref lists
// and HEAD are loaded once it is open, and the default revision once HEAD
// resolves.
func (m *Model) Init() tea.Cmd {
	cmds := []tea.Cmd{m.openCmd(), m.relabelCmd(), m.labelsCmd(), m.manage.Init()}
	for _, p := range m.plugins {
		cmds = append(cmds, wrapTab(p.id, p.tab.Init()))
	}
	return tea.Batch(append(cmds, m.gotoItem())...)
}

// SetSize sets the screen's size before Init. Later resizes arrive as
// tea.WindowSizeMsg, through Update, which also re-renders what depends on
// the width.
func (m *Model) SetSize(width, height int) {
	m.width = width
	m.height = height
	m.layout()
	m.picker = m.picker.SetHeight(m.contentH).SetWidth(m.width)
}

// Update handles messages for the detail screen. After every message the
// layout is recomputed (the control row and the bar under it can change
// height with state), each list's scroll offset is adjusted to keep its
// cursor in view, and the background renders the new state needs are
// started.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	m.layout()
	m.picker = m.picker.SetHeight(m.contentH).SetWidth(m.width)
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
		m.readme = m.readme.SetDark(m.dark)
		return m.toPlugins(msg)

	case tabMsg:
		return m.replyToPlugin(msg)

	case relabeledMsg:
		// Waiting first, then asking: no change is missed.
		return m, tea.Batch(m.relabelCmd(), m.labelsCmd())

	case labelsMsg:
		if msg.id != m.req.labels {
			return m, nil // asked for again since
		}
		m.notes, m.headerFor = msg.notes, 0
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
		case errors.Is(msg.err, git.ErrNoHead):
			m.noHead = true
		default:
			m.headErr = msg.err
		}
		if m.goal.rev != "" {
			// HEAD's, if it is not there.
			return m, m.findRevCmd(m.goal.rev)
		}
		return m.selectDefault()

	case revFoundMsg:
		return m.revFound(msg)

	case pathFoundMsg:
		return m.pathFound(msg)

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
		m, told := m.toPlugins(tui.RevMsg{Commit: m.rev})
		return m, tea.Batch(m.loadPinned(), told, m.findPathCmd())

	case readme.AbsentMsg:
		// The revision has no README, so its tab disappears; leave it for
		// the Code tab if it was active.
		if msg.Rev == m.rev && m.tab == tabReadme {
			return m.switchTab(tabCode)
		}
		return m, nil

	case code.OpenMsg:
		// For the revision pinned since, the entry may be another file, or
		// none: it is not opened.
		if msg.Rev != m.rev {
			return m, nil
		}
		return m.openEntry(msg.Entry)

	case code.DiffMsg:
		return m.openDiff(msg.Commit, "")

	case file.CloseMsg:
		if msg.Path != m.file.Path() {
			return m, nil
		}
		return m.closeFile()

	case file.MissingMsg:
		if msg.Path != m.file.Path() {
			return m, nil
		}
		m.file = m.file.Close()
		m.tab = tabCode
		m.code = m.code.ShowMissing(msg.Dir, msg.Path)
		return m, m.ensureTabLoaded()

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

	case history.OpenMsg:
		m, cmd := m.jumpTo(git.CommitRef(msg.Commit))
		m.tab = tabCode
		return m, cmd

	case history.DiffMsg:
		return m.openDiff(msg.Commit, "")

	case picker.PickedMsg:
		base := m.pickerBase
		m.pickerBase = false
		if base {
			var cmd tea.Cmd
			m.diff, cmd = m.diff.CompareWith(msg.Ref)
			return m, cmd
		}
		return m.jumpTo(msg.Ref)

	case manage.UpdatedMsg:
		m.repo, m.headerFor = msg.Repo, 0
		repo := msg.Repo
		// The plugin tabs hold the repository as it was: tell them of the
		// save, a rename perhaps, so an address they show stays right.
		m, told := m.toPlugins(tui.RenamedMsg{Repo: repo})
		return m, tea.Batch(told, func() tea.Msg { return UpdatedMsg{Repo: repo} })

	case manage.DeletedMsg:
		m, _ = m.leave()
		return m, func() tea.Msg { return DeletedMsg{Repo: msg.Repo, Err: msg.Err} }

	case tea.KeyPressMsg:
		return m.handleKey(msg)
	}

	// The rest is the components': pastes into the picker's hash box or
	// the file's find, and the replies to their jobs.
	var set tea.Cmd
	m.manage, set = m.manage.Update(msg)
	var pick, dif, fil, hist, cod, rdm tea.Cmd
	m.readme, rdm = m.readme.Update(msg)
	m.picker, pick = m.picker.Update(msg)
	m.diff, dif = m.diff.Update(msg)
	m.file, fil = m.file.Update(msg)
	m.history, hist = m.history.Update(msg)
	m.code, cod = m.code.Update(msg)
	return m, tea.Batch(rdm, pick, dif, fil, hist, cod, set)
}

// fallbackRef selects the first branch (or, without branches, the first tag)
// when HEAD does not resolve but the repository has refs (HEAD names a branch
// that was never created, for example), so the screen still has something to
// show.
func (m Model) fallbackRef() (Model, tea.Cmd) {
	if !m.noHead || m.ref.Full != "" || m.goal.rev != "" {
		return m, nil // or a Target's revision is being found
	}
	switch {
	case len(m.branches) > 0:
		return m.selectRef(m.branches[0])
	case len(m.tags) > 0:
		return m.selectRef(m.tags[0])
	}
	if m.uninitialized() && m.tab == tabReadme {
		m.tab = tabCode // where the notice is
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
	m.code, m.fileNotice, m.notice = m.code.ClearNote(), "", ""
	if m.picker.IsOpen() {
		var cmd tea.Cmd
		m.picker, cmd = m.picker.Update(msg)
		return m, cmd
	}
	if m.file.Finding() {
		return m.updateFile(msg)
	}
	if m.onManage() && m.manage.Typing() {
		return m.updateManage(msg)
	}
	if i, ok := m.pluginShown(); ok && m.plugins[i].tab.Typing() {
		return m.updatePlugin(i, msg)
	}

	switch msg.String() {
	case "esc", "q": // a step back, the same with either
		if i, ok := m.pluginNested(); ok {
			return m.updatePlugin(i, msg)
		}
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
	case "y", "Y":
		return m.copyLink(msg.String() == "Y")
	case "?":
		m.footer = m.footer.Toggle()
		return m, nil
	}
	if m.git == nil {
		return m, nil // still opening, or failed to open
	}
	if m.uninitialized() {
		// Nothing to browse, but the plugins' tabs and the Manage tab, if
		// offered.
		switch msg.String() {
		case "tab":
			return m.cycleTab(1)
		case "shift+tab":
			return m.cycleTab(-1)
		}
		if m.onManage() {
			return m.updateManage(msg)
		}
		if i, ok := m.pluginShown(); ok {
			return m.updatePlugin(i, msg)
		}
		return m, nil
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
	if m.onManage() {
		return m.updateManage(msg)
	}
	if i, ok := m.pluginShown(); ok {
		return m.updatePlugin(i, msg)
	}
	if m.rev == "" {
		return m, nil // no revision to browse yet
	}
	return m.handleContentKey(msg)
}

// onManage reports whether the Manage tab is shown: active, with no file
// or diff open over it.
func (m Model) onManage() bool {
	return m.tab == tabManage && !m.file.IsOpen() && !m.diff.IsOpen() && !m.picker.IsOpen()
}

// updateManage hands msg to the Manage tab.
func (m Model) updateManage(msg tea.Msg) (Model, tea.Cmd) {
	var cmd tea.Cmd
	m.manage, cmd = m.manage.Update(msg)
	return m, cmd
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
	m.file = m.file.Close()
	m.tab = tabCode
	m.code = m.code.Show(browse.ParentDir(p), p)
	return m, m.ensureTabLoaded()
}

// leave asks the parent to return to the repository list, stopping the
// screen's background work: whatever is still loading gives up.
func (m Model) leave() (Model, tea.Cmd) {
	m.file = m.file.Close()
	m.diff = m.diff.Close()
	m.history = m.history.Close()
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
	s := revState{ref: m.ref, rev: m.rev, tab: m.tab, code: m.code.Place()}
	s.history = m.history.Place()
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
	m.code = m.code.Resume(s.code)
	m.history = m.history.Resume(s.history)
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
		dir := ""
		if m.file.IsOpen() {
			dir = browse.ParentDir(m.file.Path())
		}
		m.code = m.code.Show(dir, "")
	}
	m.code = m.code.Reset()
	m.readme = m.readme.Reset()
	m.file = m.file.Unload()
	m.history = m.history.Reset()
	m.ref = ref
	m.rev = ""
	m.req.path = 0 // the Target's path, if it is being found, is not shown
	m.tipCommit, m.tipErr = nil, nil
	return m, m.resolveCmd(rev)
}

// loadPinned starts the loads for a freshly pinned revision: the README (so
// the tab bar knows whether to offer it) and the active tab's content.
func (m *Model) loadPinned() tea.Cmd {
	var cmd tea.Cmd
	m.readme, cmd = m.readme.Load(m.git, m.rev)
	return tea.Batch(cmd, m.ensureTabLoaded())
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
	return !m.readme.Absent()
}

// visibleTabs is the ordered list of tabs to show. README is dropped when the
// revision has no README.
func (m Model) visibleTabs() []tab {
	var tabs []tab
	switch {
	case m.uninitialized():
		tabs = []tab{tabCode} // in place of the notice
	case m.showReadme():
		tabs = []tab{tabReadme, tabCode, tabHistory}
	default:
		tabs = []tab{tabCode, tabHistory}
	}
	for i := range m.plugins {
		tabs = append(tabs, tabPlugin+tab(i))
	}
	if m.manage.Available() {
		tabs = append(tabs, tabManage)
	}
	return tabs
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
		var cmd tea.Cmd
		m.code, cmd = m.code.Update(msg)
		return m, cmd
	case tabHistory:
		var cmd tea.Cmd
		m.history, cmd = m.history.Update(msg)
		return m, cmd
	}
	return m, nil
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
		var cmd tea.Cmd
		m.readme, cmd = m.readme.Load(m.git, m.rev)
		return cmd
	case tabCode:
		var cmd tea.Cmd
		m.code, cmd = m.code.Load(m.git, m.rev)
		return cmd
	case tabHistory:
		var cmd tea.Cmd
		m.history, cmd = m.history.Load(m.git, m.rev)
		return cmd
	}
	return nil
}

// layout recomputes the content region and resizes the viewports. It
// measures the rows above and below the content without rendering them, but
// for the header (whose description wraps), rendered only when the width
// changes.
func (m *Model) layout() {
	m.footer = m.footer.SetWidth(m.width)
	if m.width <= 0 || m.height <= 0 {
		return
	}
	if m.headerFor != m.width {
		m.header, m.headerFor = m.renderHeader(), m.width
	}
	top := lipgloss.Height(m.header) + 2 + controlRowHeight + m.barHeight()
	// One blank line above and below the content, and the footer.
	m.contentH = max(m.height-top-m.footer.Height(m.hints()...)-2, 1)
	m.readme = m.readme.SetSize(m.width, m.contentH)
	m.file = m.file.SetSize(m.maxWidth(), m.contentH)
	m.diff = m.diff.SetSize(m.maxWidth(), m.contentH)
	m.history = m.history.SetSize(m.maxWidth(), m.contentH)
	m.code = m.code.SetSize(m.maxWidth(), m.contentH)
	m.manage = m.manage.SetWidth(m.maxWidth()).SetHeight(m.contentH)
	if len(m.plugins) > 0 {
		m.plugins = append(m.plugins[:0:0], m.plugins...) // as updatePlugin
		for i := range m.plugins {
			m.plugins[i].tab = m.plugins[i].tab.SetSize(m.maxWidth(), m.contentH)
		}
	}
}
