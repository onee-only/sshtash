// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package server serves sshtash over SSH. A session with a terminal gets the
// TUI (internal/frontend, see tui); a git client's commands, git-upload-pack
// and git-receive-pack, get the repository they name, so the clone
// addresses the TUI shows work (see command). Package conn keeps the
// connections, and who each client is.
//
// Every client is let in. Whoever authenticates with one of the admin's keys,
// or connects from one of the admin's addresses (Options.Access), is the
// admin, who may push, change the catalog, and see the private repositories;
// everyone else is anonymous, and may only read the public ones.
package server

import (
	"context"
	"net"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
	"charm.land/wish/v2/activeterm"
	"charm.land/wish/v2/bubbletea"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/command"
	"github.com/onee-only/sshtash/internal/server/conn"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/server/tui"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/tasks"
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
	// and git commands alike. A file written raw waits for its fetches'
	// slots (see Pool.Fetches).
	Pool *git.Pool
	// FileSize and RenderSize are the TUI's (see frontend.Options).
	FileSize, RenderSize int64
	// Manage creates, updates and deletes repositories from the TUI, and
	// writes the admin's pushes; nil leaves the catalog browsed only. It
	// tells the plugins of what it changes (see host.Host.Manager).
	Manage *repos.Manager
	// Plugins are asked about each ref a push changes, told of the
	// repositories pushed to, and add tabs to the TUI; nil for none.
	Plugins Plugins
}

// Plugins is what the server has the plugins do (see host.Host): check
// pushes and write their items for the commands, and add tabs, labels and
// settings to the TUI.
type Plugins interface {
	command.Plugins
	tui.Plugins
}

// Server is an SSH server for the TUI and git fetches.
type Server struct {
	ssh      *ssh.Server
	commands *command.Server
	// running counts the commands being served (see Shutdown).
	running *tasks.Group

	// endTUI ends the context every TUI program runs in: them all.
	endTUI context.CancelFunc
}

// New builds a Server. It does not listen yet; see ListenAndServe and Serve.
func New(opts Options) (*Server, error) {
	// The TUI's context is the server's, not a request's: it lives until
	// Shutdown or Close ends every session.
	screens, endTUI := context.WithCancel(context.Background())
	running := &tasks.Group{}
	s := &Server{
		endTUI:  endTUI,
		running: running,
		commands: command.New(command.Options{
			Repos:   opts.Repos,
			Pool:    opts.Pool,
			Idle:    opts.GitIdleTimeout,
			Plugins: opts.Plugins,
			Write:   opts.Manage,
			Running: running,
		}),
	}

	srv, err := wish.NewServer(
		wish.WithAddress(opts.Addr),
		wish.WithHostKeyPath(opts.HostKeyPath),
		conn.Authenticate,
		func(srv *ssh.Server) error {
			srv.HandshakeTimeout = opts.HandshakeTimeout
			srv.ConnectionFailedCallback = connectionFailed
			var limit *conn.Limit
			if opts.MaxConns > 0 || opts.MaxConnsPerAddr > 0 {
				limit = conn.NewLimit(opts.MaxConns, opts.MaxConnsPerAddr, opts.Access)
			}
			sessions := &conn.Sessions{
				Max:  opts.MaxSessionsPerConn,
				Idle: opts.SessionlessTimeout,
			}
			srv.ConnCallback = func(ctx ssh.Context, c net.Conn) net.Conn {
				if limit != nil {
					if c = limit.Accept(ctx, c); c == nil {
						return nil
					}
				}
				sessions.Track(ctx, c)
				return c
			}
			srv.ChannelHandlers = map[string]ssh.ChannelHandler{"session": sessions.Handle}
			srv.SessionRequestCallback = conn.Started
			return nil
		},
		wish.WithMiddleware(
			// Run last to first: every session's client is identified as
			// the admin or anonymous, and logged; git commands are served,
			// and then addresses, raw or told how to be had without a
			// terminal, before activeterm turns away the other sessions
			// without one, and what is left of them is the TUI. (A session
			// that panics is ended by the ssh package, with exit status 1.)
			bubbletea.Middleware(tui.Handler(screens, tui.Options{
				CloneAddr:   opts.CloneAddr,
				SourceURL:   opts.SourceURL,
				IdleTimeout: opts.IdleTimeout,
				Repos:       opts.Repos,
				Pool:        opts.Pool,
				FileSize:    opts.FileSize,
				RenderSize:  opts.RenderSize,
				Manage:      opts.Manage,
				Plugins:     opts.Plugins,
			})),
			tui.IdleNotice(opts.IdleTimeout),
			activeterm.Middleware(),
			s.commands.Addresses(opts.CloneAddr),
			s.commands.Git(),
			conn.Identify(opts.Access),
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
	<-s.running.Close()
	return err
}

// Close closes the listeners and every connection at once, and returns once
// the git commands are done with the catalog, as Shutdown does.
func (s *Server) Close() error {
	s.endTUI()
	err := s.ssh.Close()
	<-s.running.Close()
	return err
}

// connectionFailed logs a connection that never became a session: one that
// did not finish the handshake in time, or spoke something else than SSH.
// It is a debug message: the internet's scanners make many.
func connectionFailed(conn net.Conn, err error) {
	log.Debug("connection failed", "remote", conn.RemoteAddr(), "error", err)
}
