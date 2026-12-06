// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost_test

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/log/v2"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// fake is a plugin whose Start is start, with the configuration conf.
type fake struct {
	conf  any
	start func(ctx context.Context, h api.Host) (plugin.Hooks, error)
}

func (f *fake) Config() any { return f.conf }
func (f *fake) Start(ctx context.Context, h api.Host) (plugin.Hooks, error) {
	if f.start == nil {
		return plugin.Hooks{}, nil
	}
	return f.start(ctx, h)
}

func manifest(name string, p *fake) plugin.Manifest {
	return plugin.Manifest{Name: name, New: func() plugin.Plugin { return p }}
}

// world is a catalog and the repositories in it, on disk.
type world struct {
	svc    *metadata.Service
	pool   *git.Pool
	manage *repos.Manager
	data   string
}

func newWorld(t *testing.T) world {
	t.Helper()
	data := t.TempDir()
	store, err := metadata.OpenBolt(filepath.Join(data, "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	if err := os.Mkdir(filepath.Join(data, "repos"), 0o750); err != nil {
		t.Fatal(err)
	}
	svc := metadata.NewService(store)
	pool := git.NewPool(osfs.New(filepath.Join(data, "repos"), osfs.WithBoundOS()), 0)
	return world{svc: svc, pool: pool, manage: repos.New(svc, pool), data: data}
}

func (w world) create(t *testing.T, name string) metadata.Repo {
	t.Helper()
	r, err := w.manage.Create(t.Context(), repos.Change{Name: name})
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func (w world) options(tables map[string]any) pluginhost.Options {
	return pluginhost.Options{Tables: tables, Repos: w.svc, Pool: w.pool, Data: w.data}
}

// start starts a host of the plugins, stopping it as the test ends.
func start(t *testing.T, w world, tables map[string]any, plugins ...plugin.Manifest) *pluginhost.Host {
	t.Helper()
	h, err := pluginhost.New(plugins, w.options(tables))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Stop(context.Background()) })
	return h
}

func settle(t *testing.T, h *pluginhost.Host) {
	t.Helper()
	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	if err := h.Settle(ctx); err != nil {
		t.Fatal(err)
	}
}

type conf struct {
	Name  string           `toml:"name"`
	Key   api.Path         `toml:"key"`
	Keys  []api.Path       `toml:"keys"`
	Count int              `toml:"count"`
	By    map[string]keyed `toml:"by"`
	Every api.Duration     `toml:"every"`
	Size  api.Size         `toml:"size"`
}

type keyed struct {
	File api.Path `toml:"file"`
}

func (c *conf) Validate() error {
	if c.Count < 0 {
		return errors.New("count is negative")
	}
	return nil
}

// TestConfig checks a plugin's table is decoded over its defaults, its paths
// made relative to the file and the result validated; that a plugin without
// a table is not run; and what is refused.
func TestConfig(t *testing.T) {
	w := newWorld(t)
	c := &conf{Name: "default", Count: 1}
	built := []plugin.Manifest{manifest("one", &fake{conf: c}), manifest("off", &fake{})}
	opts := w.options(map[string]any{"one": map[string]any{
		"key": "k", "keys": []any{"/abs", "rel"}, "by": map[string]any{"x": map[string]any{"file": "f"}},
		"every": "90s", "size": "2KiB",
	}})
	opts.ConfigDir = "/etc/sshtash"
	h, err := pluginhost.New(built, opts)
	if err != nil {
		t.Fatal(err)
	}
	if want := (conf{Name: "default", Key: "/etc/sshtash/k", Keys: []api.Path{"/abs", "/etc/sshtash/rel"}, Count: 1}); c.Name != want.Name ||
		c.Key != want.Key || !slices.Equal(c.Keys, want.Keys) || c.Count != want.Count {
		t.Errorf("decoded %+v, want %+v", *c, want)
	}
	if c.By["x"].File != "/etc/sshtash/f" || c.Every != api.Duration(90*time.Second) || c.Size != 2048 {
		t.Errorf("decoded %+v", *c)
	}
	if got := h.Enabled(); !slices.Equal(got, []string{"one"}) {
		t.Errorf("enabled %v", got)
	}

	for _, bad := range []struct {
		tables map[string]any
		says   string
	}{
		{map[string]any{"nope": map[string]any{}}, "plugins.nope: not built into this binary"},
		{map[string]any{"one": map[string]any{"frobs": "x"}}, "plugins.one: unknown keys"},
		{map[string]any{"one": map[string]any{"count": -1}}, "plugins.one: count is negative"},
		{map[string]any{"one": map[string]any{"count": "x"}}, "plugins.one"},
		{map[string]any{"one": 3}, "plugins.one is not a table"},
		{map[string]any{"one": map[string]any{"every": "soon"}}, "not a duration"},
		{map[string]any{"one": map[string]any{"size": "2 lots"}}, "not a size"},
		{map[string]any{"off": map[string]any{"x": 1}}, "off takes no configuration"},
	} {
		if _, err := pluginhost.New([]plugin.Manifest{manifest("one", &fake{conf: &conf{}}), manifest("off", &fake{})}, w.options(bad.tables)); err == nil || !strings.Contains(err.Error(), bad.says) {
			t.Errorf("%v: %v, want an error saying %q", bad.tables, err, bad.says)
		}
	}
}

// TestLifecycle checks the plugins start by name, their tasks run until
// Stop, which waits for them, and that a plugin failing to start stops
// those started.
func TestLifecycle(t *testing.T) {
	w := newWorld(t)
	var mu sync.Mutex
	var events []string
	note := func(s string) { mu.Lock(); events = append(events, s); mu.Unlock() }
	mk := func(name string) *fake {
		return &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
			note("start " + name)
			h.Go("task", func(ctx context.Context) error {
				<-ctx.Done()
				note("stop " + name)
				return nil
			})
			return plugin.Hooks{}, nil
		}}
	}
	tables := map[string]any{"a": map[string]any{}, "b": map[string]any{}}
	h, err := pluginhost.New([]plugin.Manifest{manifest("a", mk("a")), manifest("b", mk("b"))}, w.options(tables))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if err := h.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	slices.Sort(events[2:])
	if want := []string{"start a", "start b", "stop a", "stop b"}; !slices.Equal(events, want) {
		t.Errorf("events %v, want %v", events, want)
	}

	events = nil
	failing := &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) { return plugin.Hooks{}, errors.New("bad") }}
	h, err = pluginhost.New([]plugin.Manifest{manifest("a", mk("a")), manifest("b", failing)}, w.options(tables))
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err == nil || err.Error() != "plugin b: bad" {
		t.Errorf("Start = %v", err)
	}
	if want := []string{"start a", "stop a"}; !slices.Equal(events, want) {
		t.Errorf("events %v, want %v", events, want)
	}
}

// TestStopTimesOut checks Stop gives up on a task that does not end with
// its context, saying so, and runs none started after; what the task has
// of the host, its store and its directory, it keeps until it returns.
func TestStopTimesOut(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	stored := make(chan error, 1)
	var host api.Host
	p := &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
		host = h
		h.Go("stuck", func(context.Context) error {
			<-release
			stored <- h.KV().Update(func(b api.Bucket) error { return b.Put([]byte("k"), []byte("v")) })
			return nil
		})
		return plugin.Hooks{}, nil
	}}
	var logged lockedBuffer
	opts := w.options(map[string]any{"a": map[string]any{}})
	opts.Logger = log.New(&logged)
	h, err := pluginhost.New([]plugin.Manifest{manifest("a", p)}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := h.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop = %v", err)
	}
	// Go refuses a task as it is called, saying so.
	ran := make(chan struct{}, 1)
	host.Go("late", func(context.Context) error { ran <- struct{}{}; return nil })
	if !strings.Contains(logged.String(), "Plugin task not run") {
		t.Errorf("a task started once stopped was not refused; logged:\n%s", logged.String())
	}
	close(release)
	if err := <-stored; err != nil {
		t.Errorf("the stuck task, let go, could not write to its store: %v", err)
	}
	select {
	case <-ran:
		t.Error("a task started once stopped ran")
	default:
	}
}

// lockedBuffer is a bytes.Buffer written to from any goroutine.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (l *lockedBuffer) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.Write(p)
}

func (l *lockedBuffer) String() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.b.String()
}

// TestChanged checks a plugin is told of every repository as it starts,
// then of those changed, each once however often it was told before its
// call, with what each time said together, and that a panic in one call
// does not stop the next.
func TestChanged(t *testing.T) {
	w := newWorld(t)
	one, two := w.create(t, "one"), w.create(t, "two")
	var mu sync.Mutex
	var told []string
	block := make(chan struct{})
	p := &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Changed: func(_ context.Context, id api.RepoID, what api.Changes) {
			if id == "block" {
				<-block
				return
			}
			mu.Lock()
			told = append(told, fmt.Sprintf("%s:%d", id, what))
			mu.Unlock()
			if id == "panics" {
				panic("oops")
			}
		}}, nil
	}}
	h := start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	settle(t, h)
	anything := fmt.Sprintf(":%d", api.ChangedAny)
	if want := []string{one.Path + anything, two.Path + anything}; !slices.Equal(told, want) {
		t.Errorf("told at start %v, want %v", told, want)
	}

	told = nil
	h.Changed("block", api.ChangedRefs) // holds the calls up while the rest is told
	h.Changed("x", api.ChangedRefs)
	h.Changed("panics", api.ChangedCatalog)
	h.Changed("x", api.ChangedCatalog) // merged with the first: both
	h.Changed("y", api.ChangedRefs)
	close(block)
	settle(t, h)
	refs, catalog := fmt.Sprintf(":%d", api.ChangedRefs), fmt.Sprintf(":%d", api.ChangedCatalog)
	if want := []string{"x" + anything, "panics" + catalog, "y" + refs}; !slices.Equal(told, want) {
		t.Errorf("told %v, want %v", told, want)
	}
}

// TestChangedWhileStarting checks Changed may be called as the plugins
// start, as one started may be changing repositories while the next
// starts (-race finds it otherwise).
func TestChangedWhileStarting(t *testing.T) {
	w := newWorld(t)
	told := make(chan api.RepoID, 1)
	watching := &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Changed: func(_ context.Context, id api.RepoID, _ api.Changes) {
			if id == "after" {
				told <- id
			}
		}}, nil
	}}
	h, err := pluginhost.New([]plugin.Manifest{manifest("a", &fake{}), manifest("b", watching)},
		w.options(map[string]any{"a": map[string]any{}, "b": map[string]any{}}))
	if err != nil {
		t.Fatal(err)
	}
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)
		for {
			select {
			case <-stop:
				return
			default:
				h.Changed("during", api.ChangedRefs)
			}
		}
	}()
	err = h.Start(t.Context())
	close(stop)
	<-stopped
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Stop(context.Background()) })
	h.Changed("after", api.ChangedRefs)
	settle(t, h)
	if len(told) != 1 {
		t.Error("the plugin started was not told of a change after")
	}
}

// TestPreReceive checks every plugin is asked, by name, and a refusal or a
// panic refuses, naming the plugin.
func TestPreReceive(t *testing.T) {
	w := newWorld(t)
	var asked []string
	check := func(name string, err error) *fake {
		return &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
			return plugin.Hooks{PreReceive: func(_ context.Context, _ api.Repo, u api.RefUpdate) error {
				asked = append(asked, name+" "+u.Name)
				if u.Name == "refs/heads/panic" && name == "b" {
					panic("oops")
				}
				if u.Name == "refs/heads/no" {
					return err
				}
				return nil
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}},
		manifest("a", check("a", nil)), manifest("b", check("b", errors.New("not today"))))
	ctx, repo := t.Context(), metadata.Repo{Name: "r"}
	if err := h.PreReceive(ctx, repo, git.RefUpdate{Name: "refs/heads/main"}); err != nil {
		t.Errorf("allowed: %v", err)
	}
	if err := h.PreReceive(ctx, repo, git.RefUpdate{Name: "refs/heads/no"}); err == nil || err.Error() != "b: not today" {
		t.Errorf("refused: %v", err)
	}
	if err := h.PreReceive(ctx, repo, git.RefUpdate{Name: "refs/heads/panic"}); err == nil || !strings.HasPrefix(err.Error(), "b: ") {
		t.Errorf("panicked: %v", err)
	}
	if want := []string{"a refs/heads/main", "b refs/heads/main", "a refs/heads/no", "b refs/heads/no", "a refs/heads/panic", "b refs/heads/panic"}; !slices.Equal(asked, want) {
		t.Errorf("asked %v", asked)
	}
}

// TestHost checks what a plugin reads through its Host: the catalog, by
// name and id, and the repositories.
func TestHost(t *testing.T) {
	w := newWorld(t)
	made := w.create(t, "made")
	var host api.Host
	p := &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) { host = h; return plugin.Hooks{}, nil }}
	start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	ctx := t.Context()
	if r, err := host.Repos().ByID(ctx, made.Path); err != nil || r.Name != "made" {
		t.Errorf("ByID = %+v, %v", r, err)
	}
	if _, err := host.Repos().ByID(ctx, "nope.git"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("ByID(nope) = %v", err)
	}
	if r, err := host.Repos().ByName(ctx, "made"); err != nil || r.Path != made.Path {
		t.Errorf("ByName = %+v, %v", r, err)
	}
	r, err := host.Open(ctx, made.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.HeadRef(ctx); !errors.Is(err, api.ErrNoHead) {
		t.Errorf("an empty repository's HEAD: %v", err)
	}
	if _, err := host.Open(ctx, "../outside"); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("Open outside the catalog = %v", err)
	}
	// What the catalog has not, a plugin neither pushes nor fetches.
	nowhere := api.Remote{URL: "https://127.0.0.1:1/x.git"}
	if _, err := host.Push(ctx, "nope.git", nowhere, api.SyncOptions{}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("Push of a repository not in the catalog = %v", err)
	}
	if _, err := host.Fetch(ctx, "nope.git", nowhere, api.SyncOptions{}); !errors.Is(err, api.ErrNotFound) {
		t.Errorf("Fetch into a repository not in the catalog = %v", err)
	}
	if host.Dir() != filepath.Join(w.data, "plugins", "a") {
		t.Errorf("Dir = %s", host.Dir())
	}
	if fi, err := os.Stat(host.Dir()); err != nil || !fi.IsDir() {
		t.Errorf("Dir not made: %v", err)
	}
}

// TestTemporary checks a host without a data directory
// gives the plugins temporary ones, removed as it stops.
func TestTemporary(t *testing.T) {
	w := newWorld(t)
	var dir string
	p := &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
		dir = h.Dir()
		return plugin.Hooks{}, h.KV().Update(func(b api.Bucket) error { return b.Put([]byte("k"), []byte("v")) })
	}}
	h, err := pluginhost.New([]plugin.Manifest{manifest("a", p)}, pluginhost.Options{
		Tables: map[string]any{"a": map[string]any{}}, Repos: w.svc, Pool: w.pool,
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); err != nil {
		t.Fatalf("Dir: %v", err)
	}
	if err := h.Stop(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, err := os.Stat(dir); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("the temporary Dir is left: %v", err)
	}
}

// TestNone checks a host with no plugin enabled does nothing, and makes
// nothing.
func TestNone(t *testing.T) {
	w := newWorld(t)
	h := start(t, w, nil, manifest("a", &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
		t.Error("started a plugin without a table")
		return plugin.Hooks{}, nil
	}}))
	h.Changed("x", api.ChangedAny)
	if err := h.PreReceive(t.Context(), metadata.Repo{}, git.RefUpdate{}); err != nil {
		t.Error(err)
	}
	if tabs := h.Tabs(t.Context(), tui.TabContext{}); len(tabs) != 0 {
		t.Error(tabs)
	}
	if _, err := os.Stat(filepath.Join(w.data, "plugins")); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("made the plugins' directory: %v", err)
	}
}

// TestFetchFailed checks a fetch that fails, changing nothing, leaves the
// repository's LastUpdate, and tells nobody.
func TestFetchFailed(t *testing.T) {
	w := newWorld(t)
	made := w.create(t, "made")
	var host api.Host
	var told []string
	p := &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
		host = h
		return plugin.Hooks{Changed: func(_ context.Context, id api.RepoID, _ api.Changes) { told = append(told, id) }}, nil
	}}
	h := start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	settle(t, h)
	told = nil
	if _, err := host.Fetch(t.Context(), made.Path, api.Remote{URL: "https://127.0.0.1:1/x.git"}, api.SyncOptions{}); err == nil {
		t.Fatal("fetched from nowhere")
	}
	settle(t, h)
	if now, _ := w.svc.Get(t.Context(), "made"); !now.LastUpdate.Equal(made.LastUpdate) || len(told) != 0 {
		t.Errorf("LastUpdate %v, was %v; told %v", now.LastUpdate, made.LastUpdate, told)
	}
}
