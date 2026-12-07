// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package tui serves the sessions with a terminal: the TUI
// (internal/frontend), each ended once it goes too long without a key
// pressed, or panics.
package tui

import (
	"context"
	"net/url"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/ssh"
	"charm.land/wish/v2/bubbletea"

	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/command"
	"github.com/onee-only/sshtash/internal/server/conn"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Options is what the TUI is shown with (see server.Options).
type Options struct {
	// CloneAddr is how clients reach the server, as host:port; the clone
	// addresses offered are built from it.
	CloneAddr string
	// SourceURL is where the source of the sshtash serving is.
	SourceURL string
	// IdleTimeout ends a session that goes this long without a key
	// pressed; zero lets it stay.
	IdleTimeout time.Duration
	// Repos is the catalog, and Pool opens its repositories.
	Repos *metadata.Service
	Pool  *git.Pool
	// FileSize and RenderSize are the TUI's (see frontend.Options).
	FileSize, RenderSize int64
	// Manage changes the catalog, the admin's alone; nil for none.
	Manage *repos.Manager
	// Plugins add tabs, labels and settings; nil for none.
	Plugins Plugins
}

// Plugins is what the TUI has the plugins do (see host.Host).
type Plugins interface {
	// Tabs are their tabs on a repository's screen.
	Tabs(ctx context.Context, tc ext.TabContext) []ext.Tab
	// Labels are their labels of repositories, by Path.
	Labels(ctx context.Context, repos []metadata.Repo, v access.Viewer) map[string][]ext.Label
	// Settings are their settings of a repository, on its Manage tab.
	Settings(ctx context.Context, repo metadata.Repo) []ext.Setting
	// Relabeled waits for them to say their labels changed.
	Relabeled(ctx context.Context, msg tea.Msg) tea.Cmd
}

// Handler maps a session with a terminal to the root model, its program
// run in ctx, the server's, which ends every one as it shuts down. The
// model is transport-agnostic; this only fills its Options from the PTY.
//
//nolint:contextcheck // a session's model is of its own context; its program, of ctx
func Handler(ctx context.Context, opts Options) bubbletea.Handler {
	var open detail.Opener
	if opts.Pool != nil {
		open = func(repo metadata.Repo) (detail.Git, error) {
			r, err := opts.Pool.Open(repo.Path)
			if err != nil {
				return nil, err
			}
			return r, nil
		}
	}
	var tabs detail.TabMaker
	var labels detail.LabelMaker
	var relabeled detail.Relabeled
	var settings detail.SettingMaker
	if opts.Plugins != nil {
		tabs, labels, relabeled = opts.Plugins.Tabs, opts.Plugins.Labels, opts.Plugins.Relabeled
		settings = opts.Plugins.Settings
	}
	return func(sess ssh.Session) (tea.Model, []tea.ProgramOption) {
		pty, _, _ := sess.Pty()
		// Anonymous clients see the public repositories, and change
		// nothing.
		admin := conn.IsAdmin(sess.Context())
		target := command.Target(sess.Context())
		var manage frontend.Manager
		if admin && opts.Manage != nil {
			manage = opts.Manage
		}
		var m tea.Model = frontend.New(frontend.Options{
			// The session's context ends when the client hangs up, the
			// TUI's (ctx) when the server shuts down; the session's ends
			// then too, once the program has.
			Context:    sess.Context(),
			Term:       pty.Term,
			Source:     opts.SourceURL,
			Width:      pty.Window.Width,
			Height:     pty.Window.Height,
			Repos:      opts.Repos,
			Private:    admin,
			Open:       open,
			RemoteAddr: cloneURL(opts.CloneAddr),
			Manage:     manage,
			Tabs:       tabs,
			Labels:     labels,
			Relabeled:  relabeled,
			Settings:   settings,
			Target:     target,
			FileSize:   opts.FileSize,
			RenderSize: opts.RenderSize,
		})
		failed := newFailure()
		sess.Context().SetValue(failedKey{}, failed)
		m = withRecover(sess.Context(), m, failed)
		if opts.IdleTimeout > 0 {
			idled := new(atomic.Bool)
			sess.Context().SetValue(idledKey{}, idled)
			m = withIdleTimeout(sess.Context(), m, opts.IdleTimeout, idled)
		}
		return m, []tea.ProgramOption{
			tea.WithContext(ctx),
			// Signals are the server process's, not the session's: left
			// on, an interrupt to the server would reach every program.
			tea.WithoutSignalHandler(),
		}
	}
}

// cloneURL returns the clone address of a repository, by its catalog name:
// the name uploadPack resolves. It returns nil, offering no address, when addr
// is empty.
func cloneURL(addr string) func(metadata.Repo) string {
	if addr == "" {
		return nil
	}
	return func(repo metadata.Repo) string {
		u := url.URL{Scheme: "ssh", Host: addr, Path: "/" + repo.Name + ".git"}
		return u.String()
	}
}
