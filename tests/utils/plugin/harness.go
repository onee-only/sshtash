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
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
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
	data string
	svc  *metadata.Service
	pool *git.Pool
	fs   billy.Filesystem
	root string // fs's directory
	host *pluginhost.Host
	mode api.Mode
}

// New is an empty catalog, its database and repositories in a directory of
// the test's, for a plugin to Start over.
func New(t testing.TB) *Harness {
	t.Helper()
	data := t.TempDir()
	store, err := metadata.OpenBolt(filepath.Join(data, "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	root := filepath.Join(data, "repos")
	if err := os.Mkdir(root, 0o750); err != nil {
		t.Fatal(err)
	}
	fs := osfs.New(root, osfs.WithBoundOS())
	return &Harness{t: t, data: data, svc: metadata.NewService(store), pool: git.NewPool(fs, 0), fs: fs, root: root}
}

// AddRepo catalogs a repository named name, as build makes it (nil for an
// empty one), and returns it. Once the plugin is started, it is told.
func (h *Harness) AddRepo(name string, build Fixture) api.Repo {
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
		h.host.Changed(rel, api.ChangedCatalog)
	}
	return repo
}

// SetMode has the plugin run as sshtash does in mode, api.Serve unless
// said; it is set before Start.
func (h *Harness) SetMode(mode api.Mode) { h.mode = mode }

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
		h.host.Changed(repo.Path, api.ChangedCatalog)
	}
}

// Start starts the plugin m, with its configuration table (nil for an empty
// one), stopping it as the test ends; and returns its Host, as it was
// given it.
func (h *Harness) Start(m plugin.Manifest, table map[string]any) api.Host {
	h.t.Helper()
	if table == nil {
		table = map[string]any{}
	}
	var given api.Host
	inner := m.New
	m.New = func() plugin.Plugin { return &spy{Plugin: inner(), host: &given} }
	host, err := pluginhost.New([]plugin.Manifest{m}, pluginhost.Options{
		Mode: h.mode, Tables: map[string]any{m.Name: table}, Repos: h.svc, Pool: h.pool, Data: h.data,
	})
	if err != nil {
		h.t.Fatal(err)
	}
	if err := host.Start(context.Background()); err != nil {
		h.t.Fatal(err)
	}
	h.t.Cleanup(func() { _ = host.Stop(context.Background()) })
	h.host = host
	return given
}

// spy is a plugin, keeping the Host it is started with.
type spy struct {
	plugin.Plugin
	host *api.Host
}

func (s *spy) Start(ctx context.Context, h api.Host) (plugin.Hooks, error) {
	*s.host = h
	return s.Plugin.Start(ctx, h)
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
	h.host.Changed(repo.Path, api.ChangedRefs)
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
func (h *Harness) PreReceive(name string, u api.RefUpdate) error {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.PreReceive(context.Background(), repo, u)
}

// Tabs is the plugin's tabs on the screen of the repository named name, for
// v.
func (h *Harness) Tabs(name string, v api.Viewer) []tui.Tab {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Tabs(context.Background(), tui.TabContext{Repo: repo, Viewer: v})
}

// Screen is the screen of a repository, as a session opens it, driven live:
// its tabs' commands that wait for a change wait, as in a session, and the
// messages of the rest are delivered as they come, as Until asks for them.
type Screen struct {
	l *drive.Live[detail.Model]
}

// Screen opens the screen of the repository named name, for v: its own
// tabs, then the plugin's, sized w by h. It is stopped as the test ends.
func (h *Harness) Screen(name string, v api.Viewer, w, height int) *Screen {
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
	m := detail.New(ctx, repo, open, "ssh://example/"+repo.Path, true).
		WithTabs(h.host.Tabs, v).
		WithLabels(h.host.Labels, h.host.Relabeled, v)
	m.SetSize(w, height)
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
// (api.Host.Relabel), within a few seconds.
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
func (h *Harness) Labels(name string, v api.Viewer) []tui.Label {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Labels(context.Background(), []metadata.Repo{repo}, v)[repo.Path]
}

// Settings is the plugin's settings of the repository named name, as its
// Manage tab has them.
func (h *Harness) Settings(name string) []tui.Setting {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Settings(context.Background(), repo)
}

// Export is the item it of the repository named name, as the plugin writes
// it raw for v (Hooks.Export).
func (h *Harness) Export(name string, v api.Viewer, it api.Item) (string, error) {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	var b strings.Builder
	err = h.host.Export(context.Background(), repo, v, it, &b)
	return b.String(), err
}
