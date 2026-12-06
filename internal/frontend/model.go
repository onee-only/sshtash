// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package frontend contains the root Bubble Tea model for sshtash. It is
// intentionally unaware of its transport: the same model is used when running
// locally over a real terminal (sshtash local) and when served over SSH
// (sshtash serve).
package frontend

import (
	"cmp"
	"context"
	"errors"
	"fmt"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/frontend/hello"
	"github.com/onee-only/sshtash/internal/frontend/index"
	"github.com/onee-only/sshtash/internal/frontend/licenses"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/internal/utils/slots"
)

// Options configures a new Model. Transport layers (local terminal / SSH PTY)
// fill these in with whatever information they have available.
type Options struct {
	// Context is the session's. Everything the screens do in the
	// background runs in it, so it all stops when the session ends. It
	// must not be nil.
	Context context.Context

	Term   string
	Width  int
	Height int

	// Source is where the source of the sshtash running is, shown on the
	// hello screen; empty, it is license.Source.
	Source string

	// Repos is the metadata service used to list repositories. It is injected
	// so the frontend depends only on the service, not on how repository
	// metadata is stored.
	Repos *metadata.Service
	// Private lists the private repositories too: for the admin. Without
	// it, only the public ones are listed, and so can be opened.
	Private bool

	// Open opens the git reader for a selected repository, used by the detail
	// screen. It is injected by the transport, which knows where repositories
	// live. When nil, activating a repository does nothing.
	Open detail.Opener

	// RemoteAddr returns the clone address shown for a repository (copied with
	// "c" on the detail screen). It is injected by the transport, which knows
	// how it is reachable. When nil, or when it returns "", no address is
	// offered.
	RemoteAddr func(repo metadata.Repo) string

	// Manage creates, updates and deletes repositories: on the index screen
	// ("n") and on the detail screen's Manage tab. When nil, the catalog
	// is only browsed.
	Manage Manager

	// Tabs makes the plugins' tabs for a repository's screen; nil for
	// none.
	Tabs detail.TabMaker
	// Labels is the plugins' labels of repositories: their tags in the
	// index, their notes on a repository's screen. Nil for none.
	Labels detail.LabelMaker
	// Settings is the plugins' settings of a repository, on its Manage
	// tab; nil for none.
	Settings detail.SettingMaker
	// Relabeled waits for the plugins to say their labels changed, for
	// the index and the screens to ask again; nil if they do not.
	Relabeled detail.Relabeled

	// Target is where an address has the UI open, past the hello screen
	// and the index: a repository's screen, at what it names. Nil opens
	// the hello screen.
	Target *address.Target

	// FileSize is how large a file is read to be shown or diffed, or a
	// README to be rendered, and RenderSize how large Markdown is
	// rendered, or text highlighted: each without a bound at 0.
	FileSize, RenderSize int64
}

// Manager changes the catalog; *repos.Manager is one. Its methods block, and
// run off the UI goroutine.
type Manager interface {
	// Create makes an empty repository and returns its catalog entry.
	Create(ctx context.Context, c repos.Change) (metadata.Repo, error)
	// Update renames or redescribes the repository named name and returns
	// its new catalog entry.
	Update(ctx context.Context, name string, c repos.Change) (metadata.Repo, error)
	// Delete removes the repository named name.
	Delete(ctx context.Context, name string) error
}

const (
	// minWidth and minHeight are the smallest terminal the UI is designed
	// for. Below either, every screen is replaced by a "too small" notice so
	// screens never render into a space that would garble their layout.
	minWidth  = 80
	minHeight = 24
)

// screen identifies which child screen is currently active.
type screen int

const (
	// screenHello is the first screen: which sshtash this is, and the TTY
	// diagnostics.
	screenHello screen = iota
	// screenIndex is the repository index, reached by pressing enter on the
	// hello screen.
	screenIndex
	// screenDetail is a single repository's detail view, reached by activating
	// a repository in the index.
	screenDetail
	// screenLicenses lists what sshtash is built with, and their license
	// notices, reached by pressing l on the hello screen.
	screenLicenses
)

// Model is the root Bubble Tea model. It owns the screens and switches
// between them: the hello screen first, then the repository index, and a
// repository's detail screen opened from it.
type Model struct {
	ctx    context.Context // the session's (see Options.Context)
	width  int
	height int

	screen screen
	hello  hello.Model
	index  index.Model
	detail detail.Model // the open repository's screen, while screen is screenDetail
	// licenses is the licenses screen, while screen is screenLicenses.
	licenses licenses.Model

	// open produces the git reader for a repository the user activates; nil
	// disables the detail screen.
	open       detail.Opener
	remoteAddr func(repo metadata.Repo) string
	manage     Manager         // changes the catalog; nil when it is only browsed
	tabs       detail.TabMaker // the plugins' tabs; nil for none
	labels     detail.LabelMaker
	relabeled  detail.Relabeled
	settings   detail.SettingMaker
	private    bool // the viewer is the admin (Options.Private)
	limits     limits.Limits

	// target is where the UI opens, nil at the hello screen (see
	// Options.Target); listed, whether the index has been started.
	target *address.Target
	listed bool
	svc    *metadata.Service
	// greeted is whether the hello screen's queries were sent: as the UI
	// opens, or, opened at a Target, as the hello screen is first shown.
	greeted bool

	// dark is the terminal background as last reported (assumed dark until
	// the terminal answers), passed to a detail screen when it opens.
	dark bool

	tooSmall lipgloss.Style
}

// errNotFound is what a repository that is no longer there to be seen is
// opened as.
var errNotFound = errors.New("the repository is not there any more")

// New builds the root model from the given options.
func New(opts Options) Model {
	ctx, svc, private := opts.Context, opts.Repos, opts.Private

	// The loader bridges the blocking, context-aware service call into the
	// index screen's simple Loader signature. It runs off the UI goroutine
	// inside a tea.Cmd, in the session's context: a listing still running
	// when the session ends gives up.
	loader := func(ctx context.Context, opts metadata.ListOptions) ([]metadata.Repo, error) {
		opts.PublicOnly = opts.PublicOnly || !private
		return svc.List(ctx, opts)
	}
	var create index.Creator
	if opts.Manage != nil {
		create = opts.Manage.Create
	}

	open := opts.Open
	if open != nil && !private {
		// The list may be older than the repository's turning private:
		// it is looked up again as it is opened.
		listed := open
		open = func(repo metadata.Repo) (detail.Git, error) {
			now, err := svc.Visible(ctx, repo.Name, false)
			if err != nil || now.Path != repo.Path {
				return nil, errNotFound
			}
			return listed(repo)
		}
	}

	first := screenHello
	if opts.Target != nil {
		first = screenIndex // until the Target's repository is found
	}
	return Model{
		ctx:        ctx,
		width:      opts.Width,
		height:     opts.Height,
		screen:     first,
		hello:      hello.New(opts.Term, opts.Width, opts.Height, cmp.Or(opts.Source, license.Source)),
		index:      index.New(loader).WithContext(ctx).WithCreator(create).WithTags(tagger(opts.Labels, private), relabeler(ctx, opts.Relabeled)),
		open:       open,
		manage:     opts.Manage,
		tabs:       opts.Tabs,
		labels:     opts.Labels,
		relabeled:  opts.Relabeled,
		settings:   opts.Settings,
		private:    private,
		remoteAddr: opts.RemoteAddr,
		limits: limits.Limits{
			FileSize:   opts.FileSize,
			RenderSize: opts.RenderSize,
			Renders:    slots.New(1, 0),
		},
		target:   opts.Target,
		greeted:  opts.Target == nil, // by Init
		svc:      svc,
		dark:     true,
		tooSmall: lipgloss.NewStyle().Foreground(palette.Red).Align(lipgloss.Center),
	}
}

// Init starts the diagnostics screen (terminal capability queries). The
// repository index is intentionally not initialized yet: its loader runs only
// once the user advances past diagnostics.
func (m Model) Init() tea.Cmd {
	if m.target != nil {
		// Past the hello screen, whose query of the background is asked
		// here; the rest, as it is first shown (see greet).
		return tea.Batch(tea.RequestBackgroundColor, m.findTarget())
	}
	return m.hello.Init()
}

// toHello shows the hello screen: its queries sent, the first time.
func (m Model) toHello() (tea.Model, tea.Cmd) {
	m.screen = screenHello
	if m.greeted {
		return m, nil
	}
	m.greeted = true
	return m, m.hello.Init()
}

// targetMsg is the repository the Target names, found, or not.
type targetMsg struct {
	repo metadata.Repo
	err  error
}

// findTarget finds the repository the Target names, as the viewer may see
// it.
func (m Model) findTarget() tea.Cmd {
	ctx, svc, name, private := m.ctx, m.svc, m.target.Repo, m.private
	return func() tea.Msg {
		repo, err := svc.Visible(ctx, name, private)
		return targetMsg{
			repo: repo,
			err:  err,
		}
	}
}

// targetFound opens the repository's screen at the Target, or, if it is
// not there to be seen, the index, saying so.
func (m Model) targetFound(msg targetMsg) (tea.Model, tea.Cmd) {
	if m.target == nil || m.screen != screenIndex {
		// Found as the user went elsewhere: they are not taken from it.
		m.target = nil
		return m, nil
	}
	t := *m.target
	m.target = nil
	if msg.err != nil || m.open == nil {
		m.index = m.index.SetNotice(fmt.Sprintf("There is no repository %q.", t.Repo))
		return m.toIndex()
	}
	m.screen = screenDetail // as openDetail asks, from the index
	model, cmd := m.openDetail(msg.repo, detail.Target{
		Rev:  t.Rev,
		Path: t.Path,
		Item: t.Item,
	})
	return model, cmd
}

// toIndex shows the index, listed again: started, the first time.
func (m Model) toIndex() (tea.Model, tea.Cmd) {
	m.screen = screenIndex
	m.index = m.index.SetSize(m.width, m.height)
	if !m.listed {
		m.listed = true
		cmd := m.index.Init()
		return m, cmd
	}
	var cmd tea.Cmd
	m.index, cmd = m.index.Refresh()
	return m, cmd
}

func (m Model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		return m.handleResize(msg)

	case tea.KeyPressMsg:
		if msg.String() == "ctrl+c" {
			return m, tea.Quit
		}
		// esc and q go a step back: from the index to the hello screen,
		// and from the hello screen out. The index keeps them while it
		// takes search input, and the detail screen handles them itself.
		if s := msg.String(); s == "esc" || s == "q" {
			switch {
			case m.screen == screenHello:
				return m, tea.Quit
			case m.screen == screenIndex && !m.index.Typing():
				return m.toHello()
			}
		}

	case tea.BackgroundColorMsg:
		// Answer to the hello screen's query; record it for detail screens
		// opened later, and let the active screen see it too.
		m.dark = msg.IsDark()

	case hello.LicensesMsg:
		if m.screen != screenHello {
			return m, nil
		}
		m.screen = screenLicenses
		m.licenses = licenses.New(license.Notices(), m.width, m.height)
		return m, nil

	case licenses.BackMsg:
		m.screen = screenHello
		m.licenses = licenses.Model{}
		return m, nil

	case hello.DoneMsg:
		// Advance to the repository index and kick off its initial load
		// now: from the hello screen, if it is still shown.
		if m.screen != screenHello {
			return m, nil
		}
		return m.toIndex()

	case targetMsg:
		return m.targetFound(msg)

	case index.SelectedMsg:
		// Asked for on the index: one that arrives once the user has left
		// it opens nothing.
		if m.screen != screenIndex {
			return m, nil
		}
		return m.openDetail(msg.Repo, detail.Target{})

	case detail.BackMsg:
		// Leave the detail view and return to the repository index, listed
		// again: what was seen there may have changed it.
		m.detail.Stop()
		m.detail = detail.Model{}
		return m.toIndex()

	case detail.UpdatedMsg:
		// Renamed perhaps: the clone address follows the name.
		m.detail = m.detail.SetRemoteAddr(m.addrOf(msg.Repo))
		return m, nil

	case detail.DeletedMsg:
		m.detail.Stop()
		m.detail = detail.Model{}
		notice := "Deleted " + msg.Repo.Name + "."
		if msg.Err != nil {
			notice = "Deleted " + msg.Repo.Name + ", but its storage could not be removed."
		}
		m.index = m.index.SetNotice(notice)
		return m.toIndex()
	}
	if index.Owns(msg) {
		var cmd tea.Cmd
		m.index, cmd = m.index.Update(msg)
		return m, cmd
	}
	if m.screen != screenHello {
		// Its queries' answers, which may come as another is shown.
		m.hello, _ = m.hello.Observe(msg)
	}

	return m.updateActive(msg)
}

// openDetail switches to the detail screen for the activated repository, at
// t. The screen opens the repository itself, off the UI goroutine, and
// reports a failure to open in place. Without an opener activation does
// nothing.
func (m Model) openDetail(repo metadata.Repo, t detail.Target) (tea.Model, tea.Cmd) {
	if m.open == nil {
		return m, nil
	}
	m.detail.Stop() // the screen open before, if one is
	m.detail = detail.New(m.ctx, repo, m.open, m.addrOf(repo), m.dark, m.limits).WithTarget(t)
	if m.manage != nil {
		m.detail = m.detail.WithEditor(m.manage)
		if m.settings != nil {
			m.detail = m.detail.WithSettings(m.settings)
		}
	}
	if m.tabs != nil {
		m.detail = m.detail.WithTabs(m.tabs, access.Viewer{Admin: m.private})
	}
	if m.labels != nil {
		m.detail = m.detail.WithLabels(m.labels, m.relabeled, access.Viewer{Admin: m.private})
	}
	m.detail = m.detail.SetSize(m.width, m.height)
	m.screen = screenDetail
	cmd := m.detail.Init()
	return m, cmd
}

// addrOf is repo's clone address, "" when unknown.
func (m Model) addrOf(repo metadata.Repo) string {
	if m.remoteAddr == nil {
		return ""
	}
	return m.remoteAddr(repo)
}

// handleResize records the new size and forwards it to every screen that
// exists, so each is laid out correctly whenever it becomes active. Each
// screen owns its whole height.
func (m Model) handleResize(msg tea.WindowSizeMsg) (tea.Model, tea.Cmd) {
	m.width = msg.Width
	m.height = msg.Height

	var cmds []tea.Cmd
	var cmd tea.Cmd
	m.hello, cmd = m.hello.Update(msg)
	cmds = append(cmds, cmd)
	m.index, cmd = m.index.Update(msg)
	cmds = append(cmds, cmd)
	switch m.screen {
	case screenDetail:
		m.detail, cmd = m.detail.Update(msg)
		cmds = append(cmds, cmd)
	case screenLicenses:
		m.licenses = m.licenses.SetSize(msg.Width, msg.Height)
	}
	return m, tea.Batch(cmds...)
}

// updateActive forwards a message to whichever screen is currently active.
func (m Model) updateActive(msg tea.Msg) (tea.Model, tea.Cmd) {
	var cmd tea.Cmd
	switch m.screen {
	case screenHello:
		m.hello, cmd = m.hello.Update(msg)
	case screenIndex:
		m.index, cmd = m.index.Update(msg)
	case screenDetail:
		m.detail, cmd = m.detail.Update(msg)
	case screenLicenses:
		m.licenses, cmd = m.licenses.Update(msg)
	}
	return m, cmd
}

func (m Model) View() tea.View {
	// Guard against terminals too small for any screen to lay out correctly.
	// This takes precedence over whichever screen is active.
	if m.width < minWidth || m.height < minHeight {
		return m.tooSmallView()
	}

	// Each screen renders its whole height, footer included.
	var out string
	switch m.screen {
	case screenHello:
		out = m.hello.View()
	case screenIndex:
		out = m.index.View()
	case screenDetail:
		out = m.detail.View()
	case screenLicenses:
		out = m.licenses.View()
	}

	v := tea.NewView(out)
	v.AltScreen = true
	return v
}

// tooSmallView renders a centered notice telling the user to enlarge their
// terminal, shown whenever the window is below the minimum size.
func (m Model) tooSmallView() tea.View {
	msg := fmt.Sprintf(
		"Terminal too small\nNeed at least %d×%d, have %d×%d\nPlease enlarge the window.",
		minWidth, minHeight, m.width, m.height,
	)
	body := lipgloss.Place(
		m.width, m.height,
		lipgloss.Center, lipgloss.Center,
		m.tooSmall.Render(msg),
	)

	v := tea.NewView(body)
	v.AltScreen = true
	return v
}

// relabeler is relabeled, waiting in ctx; nil without it.
func relabeler(ctx context.Context, relabeled detail.Relabeled) func(tea.Msg) tea.Cmd {
	if relabeled == nil {
		return nil
	}
	return func(msg tea.Msg) tea.Cmd { return relabeled(ctx, msg) }
}

// tagger is the plugins' tags of the repositories listed, for the admin if
// admin; nil without labels.
func tagger(labels detail.LabelMaker, admin bool) index.Tagger {
	if labels == nil {
		return nil
	}
	return func(ctx context.Context, repos []metadata.Repo) map[string][]string {
		out := map[string][]string{}
		for path, ls := range labels(ctx, repos, access.Viewer{Admin: admin}) {
			for _, l := range ls {
				if l.Tag != "" {
					out[path] = append(out[path], l.Tag)
				}
			}
		}
		return out
	}
}
