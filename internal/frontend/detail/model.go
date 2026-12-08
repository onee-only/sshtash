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
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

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

// Model is the repository detail screen.
type Model struct {
	// ctx is the screen's: every load and background job runs in it, so
	// they all stop when the session ends or the user leaves (stop).
	ctx  context.Context
	stop context.CancelFunc
	// limits are how large what the screen reads, and renders, may be.
	limits limits.Limits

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
	head      headState

	tab tab

	// The repository's branches and tags, and the picker that lists them,
	// shown over the content area while open.
	refs       refList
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
	labels labelling

	width     int
	height    int
	contentH  int    // height available to the active tab's content
	header    string // headerView rendered for headerFor
	headerFor int    // the width header was rendered at (0 = not yet)
	sizedFor  [2]int // the width and content height the components were last sized to
}

// headState is what HEAD is, once read.
type headState struct {
	ref  git.Ref // the ref HEAD names
	none bool    // HEAD does not lead to a commit (an empty repo or a dangling HEAD)
	err  error   // HEAD could not be read at all
}

// refList is the repository's branches and tags, once listed.
type refList struct {
	loaded   bool
	err      error
	branches []git.Ref
	tags     []git.Ref
}

// labelling is how the plugins' notes of the repository are made, and the
// notes made.
type labelling struct {
	maker     LabelMaker
	relabeled Relabeled // nil if they do not change
	viewer    access.Viewer
	notes     []string
}

// New builds the detail screen for repo, in the session's ctx. The repository
// is opened through open when the screen initialises, off the UI goroutine.
// remoteAddr is the clone address the "c" binding copies, or "" when the
// transport has none. dark is the terminal background as known so far; a
// later tea.BackgroundColorMsg updates it. What the screen reads and
// renders is within l.
func New(ctx context.Context, repo metadata.Repo, open Opener, remoteAddr string, dark bool, l limits.Limits) Model {
	ctx, stop := context.WithCancel(ctx)
	return Model{
		ctx:        ctx,
		stop:       stop,
		limits:     l,
		repo:       repo,
		open:       open,
		remoteAddr: remoteAddr,
		dark:       dark,
		styles:     defaultStyles(),
		readme:     readme.New(ctx, defaultStyles().readme, l).SetDark(dark),
		file:       file.New(ctx, defaultStyles().file, l).SetDark(dark),
		diff:       diff.New(ctx, defaultStyles().diff, l),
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
	m.manage = manage.New(m.ctx, m.styles.manage, editor, m.repo).SetSize(m.maxWidth(), max(m.contentH, 1))
	return m
}

// SetRemoteAddr sets the clone address the "c" binding copies, as after a
// rename.
func (m Model) SetRemoteAddr(addr string) Model {
	m.remoteAddr = addr
	return m
}

// Init opens the repository, and starts the plugins' tabs and sections.
// The ref lists and HEAD are loaded once it is open, and the default
// revision once HEAD resolves.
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
func (m Model) SetSize(width, height int) Model {
	m.width = width
	m.height = height
	m.layout()
	return m
}

// Update handles messages for the detail screen. After every message the
// layout is recomputed (the control row and the bar under it can change
// height with state), the components resized if that changed what they
// have, and the background renders the new state needs are started.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	m, cmd := m.update(msg)
	m, shown := m.unhide()
	cmd = tea.Batch(cmd, shown)
	m.layout()
	cmd = tea.Batch(cmd, m.renderCmds())
	return m, cmd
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
		cmd := tea.Batch(m.relabelCmd(), m.labelsCmd())
		return m, cmd

	case labelsMsg:
		if msg.id != m.req.labels {
			return m, nil // asked for again since
		}
		m.labels.notes, m.headerFor = msg.notes, 0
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
		cmd := tea.Batch(m.loadHeadCmd(), m.loadRefsCmd())
		return m, cmd

	case headLoadedMsg:
		if msg.id != m.req.head {
			return m, nil
		}
		switch {
		case msg.err == nil:
			m.head.ref = msg.ref
		case errors.Is(msg.err, git.ErrNoHead):
			m.head.none = true
		default:
			m.head.err = msg.err
		}
		if m.ref.Full != "" {
			return m, nil // the user chose one meanwhile
		}
		if m.goal.rev != "" {
			// HEAD's, if it is not there.
			cmd := m.findRevCmd(m.goal.rev)
			return m, cmd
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
		m.refs.loaded = true
		m.refs.branches, m.refs.tags, m.refs.err = msg.branches, msg.tags, msg.err
		if m.picker.IsOpen() {
			m.picker = m.picker.SetRefs(m.refs.branches, m.refs.tags, true, m.refs.err)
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
		m, told := m.toPlugins(ext.RevMsg{Commit: m.rev})
		cmd := tea.Batch(m.loadPinned(), told, m.findPathCmd())
		return m, cmd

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
		if msg.Path != m.file.Path() || msg.Rev != m.rev {
			return m, nil // another file, or revision, since
		}
		m.file = m.file.Close()
		m.tab = tabCode
		m.code = m.code.ShowMissing(msg.Dir, msg.Path)
		cmd := m.ensureTabLoaded()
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
		m, told := m.toPlugins(ext.RenamedMsg{Repo: repo})
		return m, tea.Batch(told, func() tea.Msg { return UpdatedMsg{Repo: repo} })

	case manage.DeletedMsg:
		m, _ = m.leave()
		return m, func() tea.Msg {
			return DeletedMsg{
				Repo: msg.Repo,
				Err:  msg.Err,
			}
		}

	case tea.KeyPressMsg:
		return m.handleKey(msg)

	case tea.PasteMsg:
		return m.paste(msg)
	}

	// The rest is the components': the replies to their jobs.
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

// uninitialized reports whether the repository has nothing to browse: HEAD
// leads to no commit and there are no branches or tags to fall back to. The
// screen then shows a notice in place of everything below the description.
func (m Model) uninitialized() bool {
	return m.git != nil && m.head.none && m.ref.Full == "" &&
		m.refs.loaded && m.refs.err == nil && len(m.refs.branches) == 0 && len(m.refs.tags) == 0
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
	cmd := m.ensureTabLoaded()
	return m, cmd
}

// closeFile leaves the file view for the Code tab, listing the file's
// directory with the cursor on the file.
func (m Model) closeFile() (Model, tea.Cmd) {
	p := m.file.Path()
	m.file = m.file.Close()
	m.tab = tabCode
	m.code = m.code.Show(browse.ParentDir(p), p)
	cmd := m.ensureTabLoaded()
	return m, cmd
}

// Stop stops the screen's background work, as leaving it does: for a
// screen put away without being left. The zero Model has none.
func (m Model) Stop() {
	if m.stop != nil {
		m.stop()
	}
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
	// The components keep their cursors in view as they change: they are
	// sized again only as their size does, which costs each a layout (the
	// Manage tab's, a rendering whole).
	sized := [2]int{m.width, m.contentH}
	if sized == m.sizedFor {
		return
	}
	m.sizedFor = sized
	m.readme = m.readme.SetSize(m.width, m.contentH)
	m.file = m.file.SetSize(m.maxWidth(), m.contentH)
	m.diff = m.diff.SetSize(m.maxWidth(), m.contentH)
	m.history = m.history.SetSize(m.maxWidth(), m.contentH)
	m.code = m.code.SetSize(m.maxWidth(), m.contentH)
	m.manage = m.manage.SetSize(m.maxWidth(), m.contentH)
	if len(m.plugins) > 0 {
		m.plugins = append(m.plugins[:0:0], m.plugins...) // as updatePlugin
		for i := range m.plugins {
			m.plugins[i].tab = m.plugins[i].tab.SetSize(m.maxWidth(), m.contentH)
		}
	}
	m.picker = m.picker.SetSize(m.width, m.contentH)
}
