// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package plugin_util runs a plugin as sshtash does, for its tests: over a
// catalog and repositories of the test's own, on disk, with sshtash's own
// plugin host.
//
//	h := plugin_util.New(t)
//	h.AddRepo("proj", plugin_util.Linear)
//	h.Start(mine.Manifest, map[string]any{"key": "value"})
//	h.Changed("proj")
//	h.Settle()
package plugin_util

import (
	"context"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/limits"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/host"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// Fixture makes a bare repository at dir, which does not exist yet, as a
// test wants it: with go-git, git, or one of those here.
type Fixture func(dir string) error

// Fixtures of sshtash's own tests, made with fixed times and authors.
var (
	// Linear is one branch, main, of a few commits.
	Linear Fixture = fixture(git_util.LinearHistory)
	// Branched is main and a feature branch off it, feature/widget
	// checked out (HEAD).
	Branched Fixture = fixture(git_util.Branched)
	// Tagged is a few commits, with lightweight and annotated tags.
	Tagged Fixture = fixture(git_util.Tagged)
)

// fixture is a Fixture of one of tests/utils/git's.
func fixture(build func(billy.Filesystem, string) *git_util.Builder) Fixture {
	return func(dir string) error {
		return build(osfs.New(filepath.Dir(dir), osfs.WithBoundOS()), filepath.Base(dir)).Err()
	}
}

// Harness is a catalog and its repositories, and a plugin run over them.
type Harness struct {
	t    testing.TB
	st   *storage.Storage
	svc  *metadata.Service
	pool *git.Pool
	fs   billy.Filesystem
	root string // fs's directory
	host *host.Host
}

// New is an empty catalog, its database and repositories in a directory of
// the test's, for a plugin to Start over.
func New(t testing.TB) *Harness {
	t.Helper()
	st, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	store, err := metadata.Open(st)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return &Harness{
		t:    t,
		st:   st,
		svc:  metadata.NewService(store),
		pool: git.NewPool(st.Repos(), git.Limits{}),
		fs:   st.Repos(),
		root: filepath.Join(st.Path(), "repos"),
	}
}

// AddRepo catalogs a repository named name, as build makes it (nil for an
// empty one), and returns it. Once the plugin is started, it is told.
func (h *Harness) AddRepo(name string, build Fixture) metadata.Repo {
	h.t.Helper()
	rel := strings.ReplaceAll(name, "/", "_") + ".git"
	if build == nil {
		if err := git.Init(h.fs, rel); err != nil {
			h.t.Fatal(err)
		}
	} else if err := build(filepath.Join(h.root, rel)); err != nil {
		h.t.Fatalf("plugin_util: %s: %v", name, err)
	}
	now := time.Now()
	repo := metadata.Repo{Name: name, Path: rel, Created: now, LastUpdate: now}
	if err := h.svc.Create(context.Background(), repo); err != nil {
		h.t.Fatal(err)
	}
	if h.host != nil {
		h.host.Changed(rel, repos.ChangedCatalog)
	}
	return repo
}

// RemoveRepo takes the repository named name out of the catalog, as
// deleting it does, and tells the plugin.
func (h *Harness) RemoveRepo(name string) {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	if err := h.svc.Delete(context.Background(), name); err != nil {
		h.t.Fatal(err)
	}
	h.pool.Forget(repo.Path)
	if h.host != nil {
		h.host.Changed(repo.Path, repos.ChangedCatalog)
	}
}

// Start starts the plugin m, with its configuration table (nil for an empty
// one), stopping it as the test ends; and returns its Host, as it was
// given it.
func (h *Harness) Start(m plugin.Manifest, table map[string]any) plugin.Host {
	h.t.Helper()
	if table == nil {
		table = map[string]any{}
	}
	var given plugin.Host
	inner := m.New
	m.New = func() plugin.Agent { return &spy{Agent: inner(), host: &given} }
	ph, err := host.New([]plugin.Manifest{m}, host.Options{
		Tables: map[string]any{m.Name: table}, Repos: h.svc, Pool: h.pool, Storage: h.st,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := ph.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = ph.Stop(context.Background()) })
	h.host = ph
	return given
}

// spy is an agent, keeping the Host it is started with.
type spy struct {
	plugin.Agent
	host *plugin.Host
}

func (s *spy) Start(ctx context.Context, h plugin.Host) (plugin.Hooks, error) {
	*s.host = h
	return s.Agent.Start(ctx, h)
}

// Changed tells the plugin the repository named name changed, as a push
// to it does.
func (h *Harness) Changed(name string) {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	h.pool.Forget(repo.Path) // what was written behind its back shows
	h.host.Changed(repo.Path, repos.ChangedRefs)
}

// Settle waits for the plugin to be told of every change, for a few
// seconds at most.
func (h *Harness) Settle() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.host.Settle(ctx); err != nil {
		h.t.Fatal("plugin_util: the plugin did not settle")
	}
}

// PreReceive asks the plugin whether a push to the repository named name
// may make u.
func (h *Harness) PreReceive(name string, u git.RefUpdate) error {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.PreReceive(context.Background(), repo, u)
}

// Tabs is the plugin's tabs on the screen of the repository named name, for
// v.
func (h *Harness) Tabs(name string, v access.Viewer) []ext.Tab {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Tabs(context.Background(), ext.TabContext{Repo: repo, Viewer: v})
}

// Screen is the screen of a repository, as a session opens it, driven live:
// its tabs' commands that wait for a change wait, as in a session, and the
// messages of the rest are delivered as they come, as Until asks for them.
type Screen struct {
	l *drive.Live[detail.Model]
}

// Screen opens the screen of the repository named name, for v: its own
// tabs, then the plugin's, and the admin's Manage tab, with the plugin's
// sections, sized w by h. It is stopped as the test ends.
func (h *Harness) Screen(name string, v access.Viewer, w, height int) *Screen {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	open := func(repo metadata.Repo) (detail.Git, error) {
		r, err := h.pool.Open(repo.Path)
		if err != nil {
			return nil, err
		}
		return r, nil
	}
	ctx, cancel := context.WithCancel(context.Background())
	limits := limits.Limits{
		FileSize:   git_util.FileSize,
		RenderSize: git_util.RenderSize,
	}
	m := detail.New(ctx, repo, open, "ssh://example/"+repo.Path, true, limits)
	if v.Admin {
		m = m.WithEditor(h.host.Manager()).WithSections(h.host.Sections)
	}
	m = m.WithTabs(h.host.Tabs, v).
		WithLabels(h.host.Labels, h.host.Relabeled, v)
	m = m.SetSize(w, height)
	s := &Screen{l: drive.Start(m, m.Init())}
	h.t.Cleanup(func() { s.l.Model().Stop(); cancel() })
	return s
}

// View is what the screen shows, as text, without its styles.
func (s *Screen) View() string { return ansi.Strip(s.l.Model().View()) }

// Press sends key presses, as drive.Press does.
func (s *Screen) Press(keys ...string) { s.l.Press(keys...) }

// Send delivers msg to the screen now.
func (s *Screen) Send(msg tea.Msg) { s.l.Send(msg) }

// Until delivers the messages the screen's commands yield until ok says
// what it shows is as the test waits for it to be; false if it is not
// within d.
func (s *Screen) Until(ok func(view string) bool, d time.Duration) bool {
	return s.l.Until(func(detail.Model) bool { return ok(s.View()) }, d)
}

// Left reports whether the screen has said the session is to leave it, as
// esc or q does with nothing to step back from.
func (s *Screen) Left() bool {
	return s.l.Saw(func(msg tea.Msg) bool { _, ok := msg.(detail.BackMsg); return ok })
}

// Relabeled reports whether do has the plugin say its labels changed
// (plugin.Host.Relabel), within a few seconds.
func (h *Harness) Relabeled(do func()) bool {
	h.t.Helper()
	wait := h.host.Relabeled(h.t.Context(), true)
	do()
	told := make(chan bool, 1)
	go func() { told <- wait() == true }()
	select {
	case ok := <-told:
		return ok
	case <-time.After(5 * time.Second):
		return false
	}
}

// Labels is the plugin's labels of the repository named name, for v.
func (h *Harness) Labels(name string, v access.Viewer) []ext.Label {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Labels(context.Background(), []metadata.Repo{repo}, v)[repo.Path]
}

// Sections is the plugin's sections of the Manage tab of the repository
// named name, as the admin's screen makes them.
func (h *Harness) Sections(name string) []ext.Section {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Sections(context.Background(), ext.TabContext{Repo: repo, Viewer: access.Viewer{Admin: true}})
}

// Export is the item it of the repository named name, as the plugin writes
// it raw for v (Hooks.Export).
func (h *Harness) Export(name string, v access.Viewer, it address.Item) (string, error) {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	var b strings.Builder
	err = h.host.Export(context.Background(), repo, v, it, &b)
	return b.String(), err
}
