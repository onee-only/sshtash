// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package server serves sshtash over SSH. A session with a terminal gets the
// TUI (internal/frontend); a git client's commands, git-upload-pack and
// git-receive-pack, get the repository they name, so the clone addresses the
// TUI shows work.
//
// Every client is let in. Whoever authenticates with one of the admin's keys,
// or connects from one of the admin's addresses (Options.Access), is the
// admin, who may push, change the catalog, and see the private repositories;
// everyone else is anonymous, and may only read the public ones.
package server

import (
	"context"
	"io"
	"net"
	"net/url"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
	"charm.land/wish/v2/activeterm"
	"charm.land/wish/v2/bubbletea"

	"github.com/onee-only/sshtash/internal/access"
	"github.com/onee-only/sshtash/internal/address"
	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// Options configures a Server.
type Options struct {
	// Addr is the address to listen on, as host:port.
	Addr string
	// HostKeyPath is the server's private key, created there if missing.
	HostKeyPath string
	// CloneAddr is how clients reach the server, as host:port; the clone
	// addresses offered in the TUI are built from it.
	CloneAddr string
	// SourceURL is where the source of the sshtash serving is, shown in
	// the TUI; empty, it is license.Source.
	SourceURL string
	// HandshakeTimeout is how long a client is given to finish the SSH
	// handshake; zero gives it forever.
	HandshakeTimeout time.Duration
	// MaxConns is how many connections may be open at once, and
	// MaxConnsPerAddr how many from one IP address (an IPv6 one with the
	// rest of its /64); zero is no limit. A connection over either is closed
	// as it is accepted. The admin's addresses are not counted.
	MaxConns, MaxConnsPerAddr int
	// MaxSessionsPerConn is how many sessions a connection may have open at
	// once; zero is no limit. One more is refused.
	MaxSessionsPerConn int
	// SessionlessTimeout closes a connection that goes this long without a
	// session open, once it has finished its handshake; zero lets it stay.
	SessionlessTimeout time.Duration
	// IdleTimeout ends a TUI session that goes this long without a key
	// pressed; zero lets it stay.
	IdleTimeout time.Duration
	// GitIdleTimeout ends a git command that goes this long without data
	// sent or received, waiting for its turn included; zero lets it stay.
	GitIdleTimeout time.Duration

	// Access is who the admin is; nil has no admin.
	Access *access.Policy

	// Repos is the catalog, shared by every session. A repository is
	// reachable only under its catalog Name.
	Repos *metadata.Service
	// Pool opens the catalogued repositories, at their Path, for the TUI
	// and git commands alike.
	Pool *git.Pool
	// Manage creates, updates and deletes repositories from the TUI, for
	// the admin; nil leaves the catalog browsed only.
	Manage frontend.Manager
	// Plugins are asked about each ref a push changes, told of the
	// repositories pushed to, and add tabs to the TUI; nil for none.
	Plugins Plugins
}

// Plugins is what the server has the plugins do (see pluginhost.Host).
type Plugins interface {
	// PreReceive is whether a push to repo may make u.
	PreReceive(ctx context.Context, repo metadata.Repo, u git.RefUpdate) error
	// Changed tells them what of the repository id may have changed.
	Changed(id string, what repos.Changes)
	// Tabs are their tabs on a repository's screen.
	Tabs(ctx context.Context, tc tui.TabContext) []tui.Tab
	// Labels are their labels of repositories, by Path.
	Labels(ctx context.Context, repos []metadata.Repo, v api.Viewer) map[string][]tui.Label
	// Settings are their settings of a repository, on its Manage tab.
	Settings(ctx context.Context, repo metadata.Repo) []tui.Setting
	// Relabeled waits for them to say their labels changed.
	Relabeled(ctx context.Context, msg tea.Msg) tea.Cmd
	// Export writes an item of theirs as it is, or returns
	// plugin.ErrNotMine.
	Export(ctx context.Context, repo metadata.Repo, v api.Viewer, it api.Item, w io.Writer) error
}

// Server is an SSH server for the TUI and git fetches.
type Server struct {
	ssh *ssh.Server
	git *gitServer // serves git commands

	// tui is the context every TUI program runs in; endTUI ends them all.
	tui    context.Context
	endTUI context.CancelFunc
}

// New builds a Server. It does not listen yet; see ListenAndServe and Serve.
func New(opts Options) (*Server, error) {
	// The TUI's context is the server's, not a request's: it lives until
	// Shutdown or Close ends every session.
	tui, endTUI := context.WithCancel(context.Background())
	s := &Server{tui: tui, endTUI: endTUI, git: &gitServer{repos: opts.Repos, pool: opts.Pool, idle: opts.GitIdleTimeout, plugins: opts.Plugins, write: writer(opts)}}

	srv, err := wish.NewServer(
		wish.WithAddress(opts.Addr),
		wish.WithHostKeyPath(opts.HostKeyPath),
		authenticate,
		func(srv *ssh.Server) error {
			srv.HandshakeTimeout = opts.HandshakeTimeout
			srv.ConnectionFailedCallback = connectionFailed
			var limit *connLimit
			if opts.MaxConns > 0 || opts.MaxConnsPerAddr > 0 {
				limit = newConnLimit(opts.MaxConns, opts.MaxConnsPerAddr, opts.Access)
			}
			sessions := &conns{max: opts.MaxSessionsPerConn, idle: opts.SessionlessTimeout}
			srv.ConnCallback = func(ctx ssh.Context, conn net.Conn) net.Conn {
				if limit != nil {
					if conn = limit.accept(ctx, conn); conn == nil {
						return nil
					}
				}
				sessions.track(ctx, conn)
				return conn
			}
			srv.ChannelHandlers = map[string]ssh.ChannelHandler{"session": sessions.handle}
			return nil
		},
		wish.WithMiddleware(
			// Run last to first: every session's client is identified as
			// the admin or anonymous, and logged; git commands are served,
			// and then addresses, raw or told how to be had without a
			// terminal, before activeterm turns away the other sessions
			// without one, and what is left of them is the TUI. (A session
			// that panics is ended by the ssh package, with exit status 1.)
			bubbletea.Middleware(s.teaHandler(opts)),
			idleNotice(opts.IdleTimeout),
			activeterm.Middleware(),
			addressed(s.git, opts.CloneAddr),
			gitCommands(s.git),
			identify(opts.Access),
		),
	)
	if err != nil {
		endTUI()
		return nil, err
	}
	s.ssh = srv
	return s, nil
}

// ListenAndServe listens on the configured address and serves until Shutdown
// or Close, after which it returns ssh.ErrServerClosed.
func (s *Server) ListenAndServe() error { return s.ssh.ListenAndServe() }

// Serve serves connections accepted on l, as ListenAndServe does.
func (s *Server) Serve(l net.Listener) error { return s.ssh.Serve(l) }

// Shutdown stops listening and ends every TUI session at once: they hold
// nothing that would be lost. Git commands are left to finish until ctx is
// done; then every connection still open is closed, and ctx's error
// returned. Either way, it returns once the git commands are done with the
// catalog, so that it can be closed: a push that was cut still records
// what it wrote.
func (s *Server) Shutdown(ctx context.Context) error {
	s.endTUI()
	err := s.ssh.Shutdown(ctx)
	if ctx.Err() != nil {
		_ = s.ssh.Close()
	}
	<-s.git.running.Close()
	return err
}

// Close closes the listeners and every connection at once, and returns once
// the git commands are done with the catalog, as Shutdown does.
func (s *Server) Close() error {
	s.endTUI()
	err := s.ssh.Close()
	<-s.git.running.Close()
	return err
}

// teaHandler maps a session with a terminal to the root model. The model is
// transport-agnostic; this only fills its Options from the PTY.
func (s *Server) teaHandler(opts Options) bubbletea.Handler {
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
		admin := isAdmin(sess.Context())
		target, _ := sess.Context().Value(targetKey{}).(*address.Target)
		var manage frontend.Manager
		if admin {
			manage = opts.Manage
		}
		var m tea.Model = frontend.New(frontend.Options{
			// The session's context ends when the client hangs up, the
			// TUI's (s.tui) when the server shuts down; the session's ends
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
		})
		if opts.IdleTimeout > 0 {
			idled := new(atomic.Bool)
			sess.Context().SetValue(idledKey{}, idled)
			m = withIdleTimeout(sess.Context(), m, opts.IdleTimeout, idled)
		}
		return m, []tea.ProgramOption{
			tea.WithContext(s.tui),
			// Signals are the server process's, not the session's: left
			// on, an interrupt to the server would reach every program.
			tea.WithoutSignalHandler(),
		}
	}
}

// connectionFailed logs a connection that never became a session: one that
// did not finish the handshake in time, or spoke something else than SSH.
// It is a debug message: the internet's scanners make many.
func connectionFailed(conn net.Conn, err error) {
	log.Debug("connection failed", "remote", conn.RemoteAddr(), "error", err)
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

// writer is what pushes change repositories through, as opts has them:
// telling the plugins, if any. Without a Pool nothing is served to push to.
func writer(opts Options) *repos.Manager {
	if opts.Pool == nil || opts.Repos == nil {
		return nil
	}
	m := repos.New(opts.Repos, opts.Pool)
	if opts.Plugins != nil {
		m = m.WithChanged(opts.Plugins.Changed)
	}
	return m
}
