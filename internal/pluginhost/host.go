// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package pluginhost runs sshtash's plugins (see package plugin): it
// decodes their configuration, starts and stops them, gives each its
// api.Host, and calls their hooks for the rest of sshtash, which knows
// the plugins only through it.
//
// A Host with no plugin enabled does nothing, so sshtash calls it the same
// whatever it was built with.
package pluginhost

import (
	"context"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sync"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/git/remote"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/tasks"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// Options is what a Host runs the plugins with.
type Options struct {
	// Mode is how sshtash runs.
	Mode api.Mode
	// Tables is the plugins' configuration tables, as read (config.Config's
	// Plugins). A plugin runs if it has one.
	Tables map[string]any
	// ConfigDir is the directory the configuration file is in, which paths
	// in the tables are relative to; "" for none.
	ConfigDir string

	// Repos is the catalog, and Pool the repositories' handles.
	Repos *metadata.Service
	Pool  *git.Pool
	// Data is the data directory, where the plugins have their Dir, and
	// their KV in a database of their own, plugins.db; "" for temporary
	// ones, gone once the Host stops.
	Data string

	// Logger is what the plugins log through, each under its name; nil for
	// the default.
	Logger *log.Logger
}

// Host runs the plugins. Its methods may be called from any goroutine.
type Host struct {
	opts    Options
	enabled []*running     // by name
	manage  *repos.Manager // the plugins' writes, which tell them all

	ctx    context.Context
	cancel context.CancelFunc
	tasks  tasks.Group // of Go; closed as Stop begins

	temp    string   // the temporary directory, if one was made
	db      *bolt.DB // the plugins' database, once opened
	started bool

	relabels tui.Signal // a plugin's labels changed
}

// running is a plugin the configuration enables, and its api.Host.
type running struct {
	host   *Host
	name   string
	plugin plugin.Plugin
	hooks  plugin.Hooks
	log    *log.Logger
	db     *bolt.DB
	dir    string
	// watch is set as the plugin starts, which those started before it
	// may be changing repositories meanwhile, and so calling Changed.
	watch atomic.Pointer[watcher]

	mu    sync.Mutex
	tasks int // goroutines of Go running
}

// New is a Host for the plugins built in, by name, as plugin.Registered
// returns them. It decodes the configuration of each enabled; a table for
// a plugin not built in is an error, as is one the plugin does not take.
func New(built []plugin.Manifest, opts Options) (*Host, error) {
	if names := unknown(opts.Tables, built); len(names) > 0 {
		return nil, fmt.Errorf("config: plugins.%s: not built into this binary (build with the tag plugin_%s)", names[0], names[0])
	}
	if opts.Logger == nil {
		opts.Logger = log.Default()
	}
	h := &Host{opts: opts}
	if opts.Repos != nil && opts.Pool != nil {
		h.manage = repos.New(opts.Repos, opts.Pool).WithChanged(h.Changed)
	}
	for _, m := range built {
		table, ok := opts.Tables[m.Name]
		if !ok {
			continue
		}
		p := m.New()
		if err := decode(m.Name, table, p.Config(), opts.ConfigDir); err != nil {
			return nil, err
		}
		h.enabled = append(h.enabled, &running{
			host: h, name: m.Name, plugin: p, log: opts.Logger.With("plugin", m.Name),
		})
	}
	return h, nil
}

// Enabled is the names of the plugins the configuration enables.
func (h *Host) Enabled() []string {
	out := make([]string, len(h.enabled))
	for i, p := range h.enabled {
		out[i] = p.name
	}
	return out
}

// Start starts the plugins enabled, by name, in ctx's values but not its
// end: they run until Stop. If one fails to start, those started are
// stopped, and its error returned. Each with a Changed hook is then called
// for every repository.
func (h *Host) Start(ctx context.Context) error {
	if h.started {
		return errors.New("pluginhost: started twice")
	}
	h.started = true
	h.ctx, h.cancel = context.WithCancel(context.WithoutCancel(ctx))
	if len(h.enabled) == 0 {
		return nil
	}
	if err := h.prepare(); err != nil {
		h.release()
		return err
	}
	for _, p := range h.enabled {
		if err := p.start(); err != nil {
			stopping, cancel := context.WithTimeout(context.Background(), failedStopTimeout)
			_ = h.Stop(stopping) //nolint:contextcheck // stopping what started, at once
			cancel()
			return fmt.Errorf("plugin %s: %w", p.name, err)
		}
		p.log.Info("Plugin started", "mode", h.opts.Mode)
	}
	h.reconcile()
	return nil
}

// dbOpenTimeout is how long opening the plugins' database waits for
// another sshtash to let go of it.
const dbOpenTimeout = time.Second

// prepare opens what the plugins keep their data in, under the data
// directory or else a temporary one: their database, of the catalog's
// apart, so that none of them holds up its writes, and their directories.
func (h *Host) prepare() error {
	data := h.opts.Data
	if data == "" {
		temp, err := os.MkdirTemp("", "sshtash-plugins-")
		if err != nil {
			return fmt.Errorf("pluginhost: %w", err)
		}
		h.temp, data = temp, temp
	} else if err := os.MkdirAll(data, 0o750); err != nil {
		return fmt.Errorf("pluginhost: %w", err)
	}
	db, err := bolt.Open(filepath.Join(data, "plugins.db"), 0o600, &bolt.Options{Timeout: dbOpenTimeout})
	if err != nil {
		return fmt.Errorf("pluginhost: the plugins' database: %w", err)
	}
	h.db = db
	for _, p := range h.enabled {
		p.db, p.dir = db, filepath.Join(data, "plugins", p.name)
		if err := os.MkdirAll(p.dir, 0o750); err != nil {
			return fmt.Errorf("pluginhost: %w", err)
		}
	}
	return nil
}

// release closes what prepare opened, and removes what it made
// temporarily.
func (h *Host) release() {
	if h.db != nil {
		_ = h.db.Close()
	}
	if h.temp != "" {
		_ = os.RemoveAll(h.temp)
	}
}

// start starts p.
func (p *running) start() (err error) {
	var hooks plugin.Hooks
	failed := p.recovered("Start", func() { hooks, err = p.plugin.Start(p.host.ctx, p) })
	if failed {
		return errors.New("panicked as it started")
	}
	if err != nil {
		return err
	}
	p.hooks = hooks
	if hooks.Changed != nil {
		w := newWatcher(p, hooks.Changed)
		p.watch.Store(w)
		p.Go("changes", w.run)
	}
	return nil
}

// reconcile tells the plugins watching for changes of every repository,
// as they start: what changed while they were not running.
func (h *Host) reconcile() {
	repos, err := h.opts.Repos.List(h.ctx, metadata.ListOptions{OrderBy: metadata.OrderByName, Direction: metadata.DirAsc})
	if err != nil {
		h.opts.Logger.Warn("Could not list the repositories for the plugins to catch up on", "error", err)
		return
	}
	for _, r := range repos {
		h.Changed(r.Path, api.ChangedAny)
	}
}

// failedStopTimeout is how long the plugins started are given to stop,
// as one of them fails to start.
const failedStopTimeout = 10 * time.Second

// Stop stops the plugins: their context is done, what they run in Host.Go
// after is not run, and Stop waits for what they run to return, or for ctx
// to be done, which it returns then. What was opened and made for them is
// closed and removed as what they run has returned: at once, or, if ctx
// is done first, once it has.
func (h *Host) Stop(ctx context.Context) error {
	if !h.started {
		return nil
	}
	h.cancel()
	select {
	case <-h.tasks.Close():
		h.release()
		return nil
	case <-ctx.Done():
		for _, p := range h.enabled {
			if n := p.running(); n > 0 {
				p.log.Warn("Plugin did not stop in time", "running", n)
			}
		}
		// Not from under what still runs.
		go func() {
			<-h.tasks.Done()
			h.release()
		}()
		return ctx.Err()
	}
}

// Manager changes the catalog and the repositories, telling the plugins of
// what it changes; it is the one sshtash writes through, for its TUI and
// pushes as for the plugins. It is nil without Options.Repos and Pool.
func (h *Host) Manager() *repos.Manager { return h.manage }

// Changed tells the plugins what of the repository id may have changed
// (see plugin.Hooks.Changed). It does not wait for them.
func (h *Host) Changed(id api.RepoID, what api.Changes) {
	for _, p := range h.enabled {
		if w := p.watch.Load(); w != nil {
			w.add(id, what)
		}
	}
}

// Settle waits until the plugins have been told of every change, or ctx is
// done: for tests.
func (h *Host) Settle(ctx context.Context) error {
	for _, p := range h.enabled {
		if w := p.watch.Load(); w != nil {
			if err := w.wait(ctx); err != nil {
				return err
			}
		}
	}
	return nil
}

// PreReceive asks the plugins whether a push to repo may make u: nil if
// every one allows it. The refusal names the plugin that refused.
func (h *Host) PreReceive(ctx context.Context, repo metadata.Repo, u git.RefUpdate) error {
	for _, p := range h.enabled {
		if p.hooks.PreReceive == nil {
			continue
		}
		var err error
		if p.recovered("PreReceive", func() { err = p.hooks.PreReceive(ctx, repo, u) }) {
			return fmt.Errorf("%s: failed to check the push", p.name)
		}
		if err != nil {
			return fmt.Errorf("%s: %w", p.name, err)
		}
	}
	return nil
}

// Tabs is the plugins' tabs on a repository's screen, by plugin name: each
// guarded, a panic in it recovered from as a hook's is (see guardedTab).
func (h *Host) Tabs(ctx context.Context, tc tui.TabContext) []tui.Tab {
	var tabs []tui.Tab
	for _, p := range h.enabled {
		if p.hooks.Tabs == nil {
			continue
		}
		var theirs []tui.Tab
		p.recovered("Tabs", func() { theirs = p.hooks.Tabs(ctx, tc) })
		for _, t := range theirs {
			if t != nil {
				tabs = append(tabs, p.guard(t, tc))
			}
		}
	}
	return tabs
}

// Settings is the plugins' settings of repo, by plugin name: each one's
// Get and Set guarded, a panic in them recovered from as a hook's is, and
// an error.
func (h *Host) Settings(ctx context.Context, repo metadata.Repo) []tui.Setting {
	var out []tui.Setting
	for _, p := range h.enabled {
		if p.hooks.Settings == nil {
			continue
		}
		var theirs []tui.Setting
		p.recovered("Settings", func() { theirs = p.hooks.Settings(ctx, repo) })
		for _, st := range theirs {
			if st.Get == nil || st.Set == nil || len(st.Choices) == 0 {
				continue
			}
			out = append(out, p.guardSetting(st))
		}
	}
	return out
}

// Export writes the item it of repo, as v may see it, to w: as the plugin
// whose it is writes it, each asked in turn. It returns plugin.ErrNotMine
// if it is none's.
func (h *Host) Export(ctx context.Context, repo metadata.Repo, v api.Viewer, it api.Item, w io.Writer) error {
	for _, p := range h.enabled {
		if p.hooks.Export == nil {
			continue
		}
		var err error
		if p.recovered("Export", func() { err = p.hooks.Export(ctx, repo, v, it, w) }) {
			return errFailed
		}
		if !errors.Is(err, plugin.ErrNotMine) {
			return err
		}
	}
	return plugin.ErrNotMine
}

// errFailed is what a plugin's call that panicked returns.
var errFailed = errors.New("it failed: sshtash's log says why")

// guardSetting is st, its Get and Set recovered from.
func (p *running) guardSetting(st tui.Setting) tui.Setting {
	get, set := st.Get, st.Set
	st.Get = func(ctx context.Context) (v string, err error) {
		if p.recovered("Setting.Get", func() { v, err = get(ctx) }) {
			return "", errFailed
		}
		return v, err
	}
	st.Set = func(ctx context.Context, value string) (err error) {
		if p.recovered("Setting.Set", func() { err = set(ctx, value) }) {
			return errFailed
		}
		return err
	}
	return st
}

// Labels is the plugins' labels of repos, for v, by id: each plugin's in
// turn, by name.
func (h *Host) Labels(ctx context.Context, repos []metadata.Repo, v api.Viewer) map[string][]tui.Label {
	var out map[string][]tui.Label
	for _, p := range h.enabled {
		if p.hooks.Labels == nil || len(repos) == 0 {
			continue
		}
		var theirs map[api.RepoID]tui.Label
		p.recovered("Labels", func() { theirs = p.hooks.Labels(ctx, repos, v) })
		for _, r := range repos {
			if l, ok := theirs[r.Path]; ok && (l.Tag != "" || l.Note != "") {
				if out == nil {
					out = map[string][]tui.Label{}
				}
				out[r.Path] = append(out[r.Path], l)
			}
		}
	}
	return out
}

// Relabeled is a command replying msg once a plugin says its labels
// changed (api.Host.Relabel), after it is called; nothing once ctx is
// done. See tui.Signal.
func (h *Host) Relabeled(ctx context.Context, msg tea.Msg) tea.Cmd { return h.relabels.Wait(ctx, msg) }

// recovered calls fn, recovering from a panic in it, which it logs as of
// what, and reports.
func (p *running) recovered(what string, fn func()) (panicked bool) {
	defer func() {
		if v := recover(); v != nil {
			p.log.Error("Plugin panicked", "in", what, "panic", v)
			panicked = true
		}
	}()
	fn()
	return false
}

func (p *running) running() int {
	p.mu.Lock()
	defer p.mu.Unlock()
	return p.tasks
}

// The plugin's api.Host.

var _ api.Host = (*running)(nil)

func (p *running) Mode() api.Mode      { return p.host.opts.Mode }
func (p *running) Repos() api.Repos    { return catalog{p.host.opts.Repos} }
func (p *running) KV() api.KV          { return kv{db: p.db, name: []byte(p.name)} }
func (p *running) Dir() string         { return p.dir }
func (p *running) Logger() *log.Logger { return p.log }
func (p *running) Relabel()            { p.host.relabels.Notify() }

func (p *running) Open(ctx context.Context, id api.RepoID) (api.Reader, error) {
	if _, err := p.Repos().ByID(ctx, id); err != nil {
		return nil, err
	}
	r, err := p.host.opts.Pool.Open(id)
	if err != nil {
		return nil, err
	}
	return reader{r}, nil
}

// reader is a repository, as a plugin reads it.
type reader struct{ *git.Repository }

func (r reader) Log(ctx context.Context, rev string) (api.LogIter, error) {
	l, err := r.Repository.Log(ctx, rev)
	if err != nil {
		return nil, err
	}
	return l, nil
}

func (p *running) Go(name string, fn func(ctx context.Context) error) {
	h := p.host
	end, ok := h.tasks.Start()
	if !ok {
		p.log.Warn("Plugin task not run: the plugins are stopping", "task", name)
		return
	}
	p.mu.Lock()
	p.tasks++
	p.mu.Unlock()
	go func() {
		defer end()
		defer func() {
			p.mu.Lock()
			p.tasks--
			p.mu.Unlock()
		}()
		var err error
		p.recovered(name, func() { err = fn(h.ctx) })
		if err != nil && h.ctx.Err() == nil {
			p.log.Error("Plugin task failed", "task", name, "error", err)
		}
	}()
}

func (p *running) ParseRemoteURL(raw string) (api.Endpoint, error) {
	return remote.ParseURL(raw)
}

func (p *running) LsRemote(ctx context.Context, rem api.Remote) ([]api.RemoteRef, error) {
	return git.LsRemote(ctx, rem)
}

func (p *running) Push(ctx context.Context, id api.RepoID, rem api.Remote, opts api.SyncOptions) ([]api.RefResult, error) {
	if _, err := p.Repos().ByID(ctx, id); err != nil {
		return nil, err
	}
	r, err := p.host.opts.Pool.Open(id)
	if err != nil {
		return nil, err
	}
	return r.Push(ctx, rem, opts)
}

func (p *running) Fetch(ctx context.Context, id api.RepoID, rem api.Remote, opts api.SyncOptions) ([]api.RefResult, error) {
	repo, err := p.Repos().ByID(ctx, id)
	if err != nil {
		return nil, err
	}
	var results []api.RefResult
	err = p.host.manage.Write(ctx, repo, func(r *git.Repository) (bool, error) {
		var err error
		results, err = r.Fetch(ctx, rem, opts)
		return len(results) > 0, err
	})
	return results, err
}

// catalog is the catalog, as a plugin reads it.
type catalog struct{ svc *metadata.Service }

func (r catalog) List(ctx context.Context) ([]api.Repo, error) {
	return r.svc.List(ctx, metadata.ListOptions{OrderBy: metadata.OrderByName, Direction: metadata.DirAsc})
}

func (r catalog) ByID(ctx context.Context, id api.RepoID) (api.Repo, error) {
	return r.svc.GetByPath(ctx, id)
}

func (r catalog) ByName(ctx context.Context, name string) (api.Repo, error) {
	return r.svc.Get(ctx, name)
}
