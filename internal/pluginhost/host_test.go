// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/plugin"
)

// fake is a plugin whose Start is start, with the configuration conf.
type fake struct {
	conf  any
	start func(ctx context.Context, h plugin.Host) (plugin.Hooks, error)
}

func (f *fake) Config() any { return f.conf }
func (f *fake) Start(ctx context.Context, h plugin.Host) (plugin.Hooks, error) {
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
	store  *metadata.BoltStore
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
	return world{svc: svc, pool: pool, manage: repos.New(svc, pool), store: store, data: data}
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
	return pluginhost.Options{Tables: tables, Repos: w.svc, Pool: w.pool, DB: w.store.DB(), Data: w.data}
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
	Key   plugin.Path      `toml:"key"`
	Keys  []plugin.Path    `toml:"keys"`
	Count int              `toml:"count"`
	By    map[string]keyed `toml:"by"`
	Every plugin.Duration  `toml:"every"`
	Size  plugin.Size      `toml:"size"`
}

type keyed struct {
	File plugin.Path `toml:"file"`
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
	if want := (conf{Name: "default", Key: "/etc/sshtash/k", Keys: []plugin.Path{"/abs", "/etc/sshtash/rel"}, Count: 1}); c.Name != want.Name ||
		c.Key != want.Key || !slices.Equal(c.Keys, want.Keys) || c.Count != want.Count {
		t.Errorf("decoded %+v, want %+v", *c, want)
	}
	if c.By["x"].File != "/etc/sshtash/f" || c.Every != plugin.Duration(90*time.Second) || c.Size != 2048 {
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
		return &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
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
	failing := &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) { return plugin.Hooks{}, errors.New("bad") }}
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
// its context, saying so, and runs none started after.
func TestStopTimesOut(t *testing.T) {
	w := newWorld(t)
	release := make(chan struct{})
	defer close(release)
	var host plugin.Host
	p := &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
		host = h
		h.Go("stuck", func(context.Context) error { <-release; return nil })
		return plugin.Hooks{}, nil
	}}
	h := start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
	defer cancel()
	if err := h.Stop(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Stop = %v", err)
	}
	ran := make(chan struct{}, 1)
	host.Go("late", func(context.Context) error { ran <- struct{}{}; return nil })
	select {
	case <-ran:
		t.Error("a task started once stopped ran")
	case <-time.After(20 * time.Millisecond):
	}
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
	p := &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Changed: func(_ context.Context, id plugin.RepoID, what plugin.Changes) {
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
	anything := fmt.Sprintf(":%d", plugin.ChangedAny)
	if want := []string{one.Path + anything, two.Path + anything}; !slices.Equal(told, want) {
		t.Errorf("told at start %v, want %v", told, want)
	}

	told = nil
	h.Changed("block", plugin.ChangedRefs) // holds the calls up while the rest is told
	h.Changed("x", plugin.ChangedRefs)
	h.Changed("panics", plugin.ChangedCatalog)
	h.Changed("x", plugin.ChangedCatalog) // merged with the first: both
	h.Changed("y", plugin.ChangedRefs)
	close(block)
	settle(t, h)
	refs, catalog := fmt.Sprintf(":%d", plugin.ChangedRefs), fmt.Sprintf(":%d", plugin.ChangedCatalog)
	if want := []string{"x" + anything, "panics" + catalog, "y" + refs}; !slices.Equal(told, want) {
		t.Errorf("told %v, want %v", told, want)
	}
}

// TestPreReceive checks every plugin is asked, by name, and a refusal or a
// panic refuses, naming the plugin.
func TestPreReceive(t *testing.T) {
	w := newWorld(t)
	var asked []string
	check := func(name string, err error) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{PreReceive: func(_ context.Context, _ plugin.Repo, u plugin.RefUpdate) error {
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
	var host plugin.Host
	p := &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) { host = h; return plugin.Hooks{}, nil }}
	start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	ctx := t.Context()
	if r, err := host.Repos().ByID(ctx, made.Path); err != nil || r.Name != "made" {
		t.Errorf("ByID = %+v, %v", r, err)
	}
	if _, err := host.Repos().ByID(ctx, "nope.git"); !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("ByID(nope) = %v", err)
	}
	if r, err := host.Repos().ByName(ctx, "made"); err != nil || r.Path != made.Path {
		t.Errorf("ByName = %+v, %v", r, err)
	}
	r, err := host.Open(ctx, made.Path)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := r.HeadRef(ctx); !errors.Is(err, plugin.ErrNoHead) {
		t.Errorf("an empty repository's HEAD: %v", err)
	}
	if _, err := host.Open(ctx, "../outside"); !errors.Is(err, plugin.ErrNotFound) {
		t.Errorf("Open outside the catalog = %v", err)
	}
	if host.Dir() != filepath.Join(w.data, "plugins", "a") {
		t.Errorf("Dir = %s", host.Dir())
	}
	if fi, err := os.Stat(host.Dir()); err != nil || !fi.IsDir() {
		t.Errorf("Dir not made: %v", err)
	}
}

// TestKV checks a plugin's store keeps what it is given across a restart,
// apart from the other plugins', and refuses changes in View.
func TestKV(t *testing.T) {
	w := newWorld(t)
	kvs := map[string]plugin.KV{}
	mk := func(name string) plugin.Manifest {
		return manifest(name, &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
			kvs[name] = h.KV()
			return plugin.Hooks{}, nil
		}})
	}
	tables := map[string]any{"a": map[string]any{}, "b": map[string]any{}}
	h := start(t, w, tables, mk("a"), mk("b"))
	err := kvs["a"].Update(func(b plugin.Bucket) error {
		for _, k := range []string{"x/1", "x/2", "y/1"} {
			if err := b.Put([]byte(k), []byte("v"+k)); err != nil {
				return err
			}
		}
		inner, err := b.Bucket([]byte("inner"))
		if err != nil {
			return err
		}
		return inner.Put([]byte("k"), []byte("deep"))
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = h.Stop(context.Background())

	h = start(t, w, tables, mk("a"), mk("b"))
	err = kvs["a"].View(func(b plugin.Bucket) error {
		var keys []string
		if err := b.ForEach([]byte("x/"), func(k, _ []byte) error { keys = append(keys, string(k)); return nil }); err != nil {
			return err
		}
		if !slices.Equal(keys, []string{"x/1", "x/2"}) {
			t.Errorf("x/ keys %v", keys)
		}
		inner, err := b.Bucket([]byte("inner"))
		if err != nil {
			return err
		}
		if string(inner.Get([]byte("k"))) != "deep" {
			t.Error("the inner bucket's value is lost")
		}
		if missing, err := b.Bucket([]byte("missing")); err != nil || missing.Get([]byte("k")) != nil {
			t.Errorf("a missing bucket: %v", err)
		}
		if err := b.Put([]byte("k"), nil); err == nil {
			t.Error("put in View")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = kvs["b"].View(func(b plugin.Bucket) error {
		if b.Get([]byte("x/1")) != nil {
			t.Error("b sees a's keys")
		}
		return nil
	})
	_ = h
}

// TestTemporary checks a host without a database or a data directory
// gives the plugins temporary ones, removed as it stops.
func TestTemporary(t *testing.T) {
	w := newWorld(t)
	var dir string
	p := &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
		dir = h.Dir()
		return plugin.Hooks{}, h.KV().Update(func(b plugin.Bucket) error { return b.Put([]byte("k"), []byte("v")) })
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
	h := start(t, w, nil, manifest("a", &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
		t.Error("started a plugin without a table")
		return plugin.Hooks{}, nil
	}}))
	h.Changed("x", plugin.ChangedAny)
	if err := h.PreReceive(t.Context(), metadata.Repo{}, git.RefUpdate{}); err != nil {
		t.Error(err)
	}
	if tabs := h.Tabs(t.Context(), plugin.TabContext{}); len(tabs) != 0 {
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
	var host plugin.Host
	var told []string
	p := &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
		host = h
		return plugin.Hooks{Changed: func(_ context.Context, id plugin.RepoID, _ plugin.Changes) { told = append(told, id) }}, nil
	}}
	h := start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))
	settle(t, h)
	told = nil
	if _, err := host.Fetch(t.Context(), made.Path, plugin.Remote{URL: "https://127.0.0.1:1/x.git"}, plugin.SyncOptions{}); err == nil {
		t.Fatal("fetched from nowhere")
	}
	settle(t, h)
	if now, _ := w.svc.Get(t.Context(), "made"); !now.LastUpdate.Equal(made.LastUpdate) || len(told) != 0 {
		t.Errorf("LastUpdate %v, was %v; told %v", now.LastUpdate, made.LastUpdate, told)
	}
}

// TestLabels checks the plugins' labels are gathered by repository, in
// the plugins' order (by name, as registered), empty ones and those of repositories not asked of dropped,
// and a plugin that panics left out.
func TestLabels(t *testing.T) {
	w := newWorld(t)
	labeller := func(l plugin.Label, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Labels: func(_ context.Context, repos []plugin.Repo, v plugin.Viewer) map[plugin.RepoID]plugin.Label {
				if panics {
					panic("oops")
				}
				if !v.Admin {
					return nil
				}
				return map[plugin.RepoID]plugin.Label{repos[0].Path: l, "other.git": l, repos[1].Path: {}}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", labeller(plugin.Label{Tag: "a", Note: "A"}, false)), manifest("b", labeller(plugin.Label{Tag: "b"}, false)),
		manifest("c", labeller(plugin.Label{}, true)))
	repos := []metadata.Repo{{Name: "x", Path: "x.git"}, {Name: "y", Path: "y.git"}}
	got := h.Labels(t.Context(), repos, plugin.Viewer{Admin: true})
	if len(got) != 1 || !slices.Equal(got["x.git"], []plugin.Label{{Tag: "a", Note: "A"}, {Tag: "b"}}) {
		t.Errorf("labels %v", got)
	}
	if got := h.Labels(t.Context(), repos, plugin.Viewer{}); len(got) != 0 {
		t.Errorf("for anyone: %v", got)
	}
}

// TestSettings checks the plugins' settings are gathered in the plugins'
// order, those without choices or calls dropped, a plugin whose hook
// panics left out, and a Get or Set that panics an error.
func TestSettings(t *testing.T) {
	w := newWorld(t)
	choices := []plugin.Choice{{Value: "on", Name: "On"}}
	setter := func(name string, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Settings: func(_ context.Context, repo plugin.Repo) []plugin.Setting {
				if name == "" {
					panic("oops")
				}
				get := func(context.Context) (string, error) { return repo.Path, nil }
				set := func(context.Context, string) error { return nil }
				if panics {
					get = func(context.Context) (string, error) { panic("in Get") }
					set = func(context.Context, string) error { panic("in Set") }
				}
				return []plugin.Setting{
					{Name: name, Choices: choices, Get: get, Set: set},
					{Name: "no choices", Get: get, Set: set},
					{Name: "no calls", Choices: choices},
				}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", setter("A", false)), manifest("b", setter("B", true)), manifest("c", setter("", false)))
	got := h.Settings(t.Context(), metadata.Repo{Name: "x", Path: "x.git"})
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "B" {
		t.Fatalf("settings %+v", got)
	}
	if v, err := got[0].Get(t.Context()); v != "x.git" || err != nil {
		t.Errorf("A's Get: %q %v", v, err)
	}
	if _, err := got[1].Get(t.Context()); err == nil {
		t.Error("a Get that panicked did not fail")
	}
	if err := got[1].Set(t.Context(), "on"); err == nil {
		t.Error("a Set that panicked did not fail")
	}
}

// panicky is a tab that panics: in Update on "u", in View once "v" was
// pressed, and in a command of a batch on "c".
type panicky struct{ view bool }

func (p panicky) Init() tea.Cmd               { return nil }
func (p panicky) Title() string               { return "Panicky" }
func (p panicky) SetSize(int, int) plugin.Tab { return p }
func (p panicky) Hints() []plugin.Hint        { return []plugin.Hint{plugin.Bind("u", "panic")} }
func (p panicky) Typing() bool                { return false }
func (p panicky) View() string {
	if p.view {
		panic("in View")
	}
	return "fine"
}

func (p panicky) Update(msg tea.Msg) (plugin.Tab, tea.Cmd) {
	k, _ := msg.(tea.KeyPressMsg)
	switch k.String() {
	case "u":
		panic("in Update")
	case "v":
		p.view = true
	case "c":
		return p, tea.Batch(func() tea.Msg { return "ok" }, func() tea.Msg { panic("in a command") })
	}
	return p, nil
}

// TestTabPanics checks a tab that panics, in a method or a command,
// fails: it says so, and is called no more.
func TestTabPanics(t *testing.T) {
	w := newWorld(t)
	tabs := &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Tabs: func(context.Context, plugin.TabContext) []plugin.Tab { return []plugin.Tab{panicky{}} }}, nil
	}}
	h := start(t, w, map[string]any{"p": map[string]any{}}, manifest("p", tabs))
	failed := func(tab plugin.Tab) bool {
		return strings.Contains(tab.View(), "failed") && len(tab.Hints()) == 0
	}
	key := func(k rune) tea.Msg { return tea.KeyPressMsg{Code: k, Text: string(k)} }

	for _, k := range []rune{'u', 'v'} {
		tab := h.Tabs(t.Context(), plugin.TabContext{})[0]
		if tab.Title() != "Panicky" || tab.View() != "fine" {
			t.Fatalf("%q: %s", tab.Title(), tab.View())
		}
		tab, _ = tab.Update(key(k))
		if !failed(tab) {
			t.Errorf("after %c: %q", k, tab.View())
		}
	}

	tab := h.Tabs(t.Context(), plugin.TabContext{})[0]
	tab, cmd := tab.Update(key('c'))
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("the batch: %T", cmd())
	}
	if msg := batch[0](); msg != "ok" {
		t.Errorf("a command that returns: %v", msg)
	}
	if failed(tab) {
		t.Fatal("failed before its command panicked")
	}
	tab, _ = tab.Update(batch[1]())
	if !failed(tab) {
		t.Errorf("after a command panicked: %q", tab.View())
	}
}

// linked is a tab an address opens: it has item 1, and panics in Goto on
// item 2.
type linked struct {
	panicky
	shown plugin.Item
}

func (l linked) Goto(it plugin.Item) (plugin.Tab, tea.Cmd, bool) {
	switch it.Num {
	case 1:
		l.shown = it
		return l, func() tea.Msg { return plugin.GotoMsg{Found: true} }, true
	case 2:
		panic("in Goto")
	}
	return l, nil, false
}

func (l linked) Link() plugin.Item { return l.shown }

// TestLinkerGuarded checks a guarded tab is a Linker whether it is or not:
// one that is not has no items; one that is is asked, a panic in it a tab
// failed with nothing.
func TestLinkerGuarded(t *testing.T) {
	w := newWorld(t)
	tabs := &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Tabs: func(context.Context, plugin.TabContext) []plugin.Tab { return []plugin.Tab{panicky{}, linked{}} }}, nil
	}}
	h := start(t, w, map[string]any{"p": map[string]any{}}, manifest("p", tabs))
	got := h.Tabs(t.Context(), plugin.TabContext{})
	plain, link := got[0].(plugin.Linker), got[1].(plugin.Linker)
	if _, cmd, ok := plain.Goto(plugin.Item{Num: 1}); ok || cmd != nil || plain.Link() != (plugin.Item{}) {
		t.Error("a tab that is no Linker took an item")
	}
	tab, cmd, ok := link.Goto(plugin.Item{Num: 1})
	if !ok || cmd() != (plugin.GotoMsg{Found: true}) || tab.(plugin.Linker).Link() != (plugin.Item{Num: 1}) {
		t.Errorf("Goto(1): %v, link %v", ok, tab.(plugin.Linker).Link())
	}
	if _, _, ok := link.Goto(plugin.Item{Num: 4}); ok {
		t.Error("Goto(4) taken")
	}
	if tab, _, ok := link.Goto(plugin.Item{Num: 2}); ok || !strings.Contains(tab.View(), "failed") {
		t.Errorf("a Goto that panicked: %v, %q", ok, tab.View())
	}
}

// TestExport checks the plugins are asked for an item in turn, until one
// has it; one whose hook panics fails it.
func TestExport(t *testing.T) {
	w := newWorld(t)
	exporter := func(num int, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Export: func(_ context.Context, repo plugin.Repo, v plugin.Viewer, it plugin.Item, out io.Writer) error {
				switch {
				case panics && it.Num == num:
					panic("oops")
				case it.Num != num:
					return plugin.ErrNotMine
				}
				_, err := fmt.Fprintf(out, "%s:%s admin=%v", repo.Name, it, v.Admin)
				return err
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", exporter(1, false)), manifest("b", exporter(2, false)), manifest("c", exporter(3, true)))
	repo := metadata.Repo{Name: "x", Path: "x.git"}
	var b strings.Builder
	if err := h.Export(t.Context(), repo, plugin.Viewer{Admin: true}, plugin.Item{Num: 2, Patch: true}, &b); err != nil || b.String() != "x:2.patch admin=true" {
		t.Errorf("2: %q, %v", b.String(), err)
	}
	if err := h.Export(t.Context(), repo, plugin.Viewer{}, plugin.Item{Num: 4}, io.Discard); !errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("4, none's: %v", err)
	}
	if err := h.Export(t.Context(), repo, plugin.Viewer{}, plugin.Item{Num: 3}, io.Discard); err == nil || errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("3, panicking: %v", err)
	}
}
