// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package plugin is what a plugin of sshtash is written against: how it is
// registered, started and stopped, the hooks sshtash calls it through, and
// the Host it calls sshtash through. It is the one package of sshtash a
// plugin imports (with its subpackage remote); its tests run it with
// tests/utils/plugin.
//
// A plugin lives in plugin/<name>, its implementation under
// plugin/<name>/internal, out of the other plugins' reach. Its register.go,
// the one file with a build constraint, registers it:
//
//	//go:build plugin_<name> || plugin_all
//
//	package <name>
//
//	func init() { plugin.Register(plugin.Manifest{Name: "<name>", New: impl.New}) }
//
// cmd/sshtash imports every plugin; built without its tag, a plugin's
// package is empty, and nothing of it is in the binary. Built in, a plugin
// runs only if the configuration has its table, [plugins.<name>].
//
// The types sshtash's packages share with plugins are aliases of sshtash's
// own (see Repo, Commit, Hint), and DiffView is the screen's own diff: a
// plugin uses them as they are, through this package. They are no stable
// interface: as sshtash's change, so do they, and the plugins with them.
// That is why the plugins live in this repository, built with it: the
// compiler finds what a change of sshtash breaks in them.
package plugin

import (
	"context"
	"errors"
	"fmt"
	"io"
	"regexp"
	"slices"
	"strings"
	"sync"
)

// Manifest is a plugin as registered.
type Manifest struct {
	// Name names the plugin: its directory, plugin/<Name>, its build tag,
	// plugin_<Name>, and its configuration table, [plugins.<Name>]. It is
	// lower-case letters, digits and dashes, starting with a letter.
	Name string
	// New makes the plugin, as each host that runs it does.
	New func() Plugin
}

// Plugin is a plugin, made by its Manifest's New.
type Plugin interface {
	// Config is the plugin's configuration: a pointer to a struct holding
	// its defaults, which the plugin's table is decoded over before Start.
	// A key the struct does not have is an error, as in the rest of the
	// configuration. If the struct has a Validate() error method, it is
	// called once the table is decoded. A field of type Path is relative to
	// the configuration file. Nil is a plugin without configuration: its
	// table must be empty.
	Config() any
	// Start starts the plugin, with its configuration decoded, and returns
	// the hooks it is to be called through. It must return at once: what
	// takes long, it does in h.Go. ctx is the plugin's, done when sshtash
	// stops. An error stops sshtash from starting: it is for what is wrong
	// with the configuration, not for what may come right (a daemon not
	// yet up).
	Start(ctx context.Context, h Host) (Hooks, error)
}

// Hooks are what sshtash calls a plugin through. A nil hook is not called.
// A hook that panics is recovered from, and logged: one that should have
// returned a value is taken to have failed. So is a Tab that panics, in a
// method or a command: it stops, saying it failed.
type Hooks struct {
	// Changed tells the plugin a repository may have changed, and what of
	// it: its refs (ChangedRefs), pushed to or fetched, or what the
	// catalog has of it (ChangedCatalog), made, renamed, described,
	// deleted or had its visibility changed. It is called for every
	// repository once the plugin has started, too, with ChangedAny.
	//
	// It says no more than that: the plugin finds out what changed itself,
	// comparing the repository with what it last saw (kept in its KV).
	// Calls for a repository may be merged, what each says together, and
	// are lost if sshtash stops before they are made: the call at the next
	// start is the plugin's chance to catch up. A deleted repository is one
	// Repos().ByID does not find. The calls are made one at a time, off the
	// session that caused them; one that takes long holds up the next, so
	// the plugin hands work to h.Go.
	Changed func(ctx context.Context, id RepoID, what Changes)

	// PreReceive is asked, before a push changes a ref, whether it may.
	// The push's objects are in the repository by then. An error refuses
	// the ref, telling the client the error; the push's other refs go on.
	// Every plugin with the hook must allow a ref for it to change.
	PreReceive func(ctx context.Context, repo Repo, u RefUpdate) error

	// Tabs are the plugin's tabs on a repository's screen, made each time
	// the screen opens (see Tab). ctx is the screen's, done when it is
	// left.
	Tabs func(ctx context.Context, tc TabContext) []Tab

	// Labels are the plugin's labels of repos, for v, by id: of those it
	// has one for. It is asked as the index lists repositories, as a
	// repository's screen opens, and again by both once a plugin says its
	// labels changed (Host.Relabel), so it answers at once, from what it
	// keeps; ctx is the screen's.
	Labels func(ctx context.Context, repos []Repo, v Viewer) map[RepoID]Label

	// Settings are the plugin's settings of repo, on its Manage tab, which
	// the admin alone has: asked for as the repository's screen opens, so
	// it answers at once, leaving the reading to Setting.Get. ctx is the
	// screen's.
	Settings func(ctx context.Context, repo Repo) []Setting

	// Export writes the item it of repo, as v may see it, to w, as it
	// is: what "ssh host repo:3 --raw" asks for. It returns ErrNotMine if
	// it is not the plugin's, and the next plugin is asked; any other
	// error is the client's to be told, after what was written. ctx is
	// the session's.
	Export func(ctx context.Context, repo Repo, v Viewer, it Item, w io.Writer) error
}

// ErrNotMine is what Hooks.Export returns for an item that is not the
// plugin's.
var ErrNotMine = errors.New("plugin: not an item of mine")

// Mode is how sshtash runs.
type Mode int

const (
	// Serve is "sshtash serve": the SSH server.
	Serve Mode = iota
	// Local is "sshtash local": the TUI in the local terminal. Nothing is
	// pushed.
	Local
)

func (m Mode) String() string {
	if m == Local {
		return "local"
	}
	return "serve"
}

// Path is a path in a plugin's configuration. Relative, it is taken as
// relative to the configuration file's directory, as the paths in the rest
// of the configuration are.
type Path string

var (
	registry struct {
		sync.Mutex
		plugins []Manifest
		closed  bool
	}
	validName = regexp.MustCompile(`^[a-z][a-z0-9-]*$`)
)

// Register registers a plugin. It is called from the plugin's init, in its
// register.go; it panics if m has no valid Name or no New, if the Name is
// taken, or once Registered has been called.
func Register(m Manifest) {
	registry.Lock()
	defer registry.Unlock()
	switch {
	case !validName.MatchString(m.Name):
		panic(fmt.Sprintf("plugin: %q is not a plugin name (lower-case letters, digits and dashes)", m.Name))
	case m.New == nil:
		panic("plugin: " + m.Name + " has no New")
	case registry.closed:
		panic("plugin: " + m.Name + " registered after the plugins were read: register in init")
	case slices.ContainsFunc(registry.plugins, func(p Manifest) bool { return p.Name == m.Name }):
		panic("plugin: " + m.Name + " is registered twice")
	}
	registry.plugins = append(registry.plugins, m)
}

// Registered is the plugins registered, by name. Once it is called, no more
// may be.
func Registered() []Manifest {
	registry.Lock()
	defer registry.Unlock()
	registry.closed = true
	out := slices.Clone(registry.plugins)
	slices.SortFunc(out, func(a, b Manifest) int { return strings.Compare(a.Name, b.Name) })
	return out
}
