// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package plugintest runs a plugin as sshtash does, for its tests: over a
// catalog and repositories of the test's own, on disk, with sshtash's own
// plugin host.
//
//	h := plugintest.New(t)
//	h.AddRepo("proj", git_util.LinearHistory)
//	h.Start(mine.Manifest, map[string]any{"key": "value"})
//	h.Changed("proj")
//	h.Settle()
package plugintest

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/plugin"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// Fixture builds a repository at rel in fs (see tests/utils/git's).
type Fixture func(fs billy.Filesystem, rel string) *git_util.Builder

// Harness is a catalog and its repositories, and a plugin run over them.
type Harness struct {
	t     testing.TB
	data  string
	store *metadata.BoltStore
	svc   *metadata.Service
	pool  *git.Pool
	fs    billy.Filesystem
	host  *pluginhost.Host
	mode  plugin.Mode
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
	return &Harness{t: t, data: data, store: store, svc: metadata.NewService(store), pool: git.NewPool(fs, 0), fs: fs}
}

// AddRepo catalogs a repository named name, as build makes it (nil for an
// empty one), and returns it. Once the plugin is started, it is told.
func (h *Harness) AddRepo(name string, build Fixture) plugin.Repo {
	h.t.Helper()
	rel := strings.ReplaceAll(name, "/", "_") + ".git"
	if build == nil {
		if err := git.Init(h.fs, rel); err != nil {
			h.t.Fatal(err)
		}
	} else if err := build(h.fs, rel).Err(); err != nil {
		h.t.Fatalf("plugintest: %s: %v", name, err)
	}
	now := time.Now()
	repo := metadata.Repo{Name: name, Path: rel, Created: now, LastUpdate: now}
	if err := h.svc.Create(context.Background(), repo); err != nil {
		h.t.Fatal(err)
	}
	if h.host != nil {
		h.host.Changed(rel)
	}
	return repo
}

// SetMode has the plugin run as sshtash does in mode, plugin.Serve unless
// said; it is set before Start.
func (h *Harness) SetMode(mode plugin.Mode) { h.mode = mode }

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
		h.host.Changed(repo.Path)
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
	m.New = func() plugin.Plugin { return &spy{Plugin: inner(), host: &given} }
	host, err := pluginhost.New([]plugin.Manifest{m}, pluginhost.Options{
		Mode: h.mode, Tables: map[string]any{m.Name: table}, Repos: h.svc, Pool: h.pool, DB: h.store.DB(), Data: h.data,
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
	host *plugin.Host
}

func (s *spy) Start(ctx context.Context, h plugin.Host) (plugin.Hooks, error) {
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
	h.host.Changed(repo.Path)
}

// Settle waits for the plugin to be told of every change, for a few
// seconds at most.
func (h *Harness) Settle() {
	h.t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	if err := h.host.Settle(ctx); err != nil {
		h.t.Fatal("plugintest: the plugin did not settle")
	}
}

// PreReceive asks the plugin whether a push to the repository named name
// may make u.
func (h *Harness) PreReceive(name string, u plugin.RefUpdate) error {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.PreReceive(context.Background(), repo, u)
}

// Tabs is the plugin's tabs on the screen of the repository named name, for
// v.
func (h *Harness) Tabs(name string, v plugin.Viewer) []plugin.Tab {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Tabs(context.Background(), plugin.TabContext{Repo: repo, Viewer: v})
}

// Labels is the plugin's labels of the repository named name, for v.
func (h *Harness) Labels(name string, v plugin.Viewer) []plugin.Label {
	h.t.Helper()
	repo, err := h.svc.Get(context.Background(), name)
	if err != nil {
		h.t.Fatal(err)
	}
	return h.host.Labels(context.Background(), []metadata.Repo{repo}, v)[repo.Path]
}
