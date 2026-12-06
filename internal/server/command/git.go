// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package command serves the sessions that run a command, rather than the
// TUI: git's, git-upload-pack and git-receive-pack, against the repository
// they name, and addresses (see package address), written raw or opened in
// the TUI.
package command

import (
	"context"
	"errors"
	"fmt"
	"io"
	"maps"
	"strings"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/internal/utils/tasks"
)

// Git serves the git commands a client runs over SSH, against the
// repository their argument names: git-upload-pack, for clone, fetch and
// ls-remote, and git-receive-pack, for push, the admin's alone. The other git
// services are refused, and any other session goes on to next.
func (g *Server) Git() wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			cmd := sess.Command()
			if len(cmd) == 0 || !strings.HasPrefix(cmd[0], "git-") {
				next(sess)
				return
			}
			if err := g.serve(sess, cmd); err != nil {
				wish.Errorln(sess, "sshtash: "+err.Error())
				_ = sess.Exit(1)
				return
			}
			_ = sess.Exit(0)
		}
	}
}

// Options is what a Server serves the commands with.
type Options struct {
	// Repos is the catalog, and Pool opens the repositories, and
	// serializes pushes to each.
	Repos *metadata.Service
	Pool  *git.Pool
	// Idle is how long a command may go without data before it is ended
	// (see gitWatch); zero leaves it.
	Idle time.Duration
	// Plugins check pushes, and write their items; nil for none.
	Plugins Plugins
	// Write has a push change a repository: alone, telling the plugins;
	// nil takes no pushes.
	Write *repos.Manager
	// Running counts the commands being served, so that the server can
	// wait for them to be done with the catalog, and start no more: once
	// it is closed, a command asked for is refused. Nil counts them
	// apart.
	Running *tasks.Group
}

// Plugins is what the commands have the plugins do (see host.Host).
type Plugins interface {
	// PreReceive is whether a push to repo may make u.
	PreReceive(ctx context.Context, repo metadata.Repo, u git.RefUpdate) error
	// Export writes an item of theirs as it is, or returns
	// plugin.ErrNotMine.
	Export(ctx context.Context, repo metadata.Repo, v access.Viewer, it address.Item, w io.Writer) error
}

// Server serves the sessions that run a command: git's, and addresses.
type Server struct {
	repos   *metadata.Service
	pool    *git.Pool
	idle    time.Duration
	plugins Plugins
	write   *repos.Manager
	running *tasks.Group
}

// New is a Server of opts.
func New(opts Options) *Server {
	if opts.Running == nil {
		opts.Running = &tasks.Group{}
	}
	return &Server{
		repos:   opts.Repos,
		pool:    opts.Pool,
		idle:    opts.Idle,
		plugins: opts.Plugins,
		write:   opts.Write,
		running: opts.Running,
	}
}

// errNotFound is what a client is told of a repository it cannot have, so it
// cannot tell one that is not catalogued from one that failed to open, or
// from one that is private.
var errNotFound = errors.New("repository not found")

// errClosing is what a client is told of a command it asks for as the
// server shuts down.
var errClosing = errors.New("the server is shutting down")

// serve runs the git command cmd. Its error is what the client is told.
func (g *Server) serve(sess ssh.Session, cmd []string) error {
	end, ok := g.running.Start()
	if !ok {
		return errClosing
	}
	defer end()
	var push bool
	switch cmd[0] {
	case "git-upload-pack":
	case "git-receive-pack":
		push = true
	default:
		return fmt.Errorf("%s is not supported", cmd[0])
	}
	if len(cmd) != 2 {
		return fmt.Errorf("usage: %s <repository>", cmd[0])
	}

	ctx := sess.Context()
	admin := conn.IsAdmin(ctx)
	name := metadata.NameOf(cmd[1])
	repo, err := g.repos.Visible(ctx, name, admin)
	if err != nil {
		if !errors.Is(err, metadata.ErrNotFound) {
			log.Error("looking up repository", "name", name, "error", err)
		}
		return errNotFound
	}
	if push && !admin {
		return errors.New("only the admin may push")
	}
	if push && g.write == nil {
		return errors.New("this server takes no pushes")
	}
	if push {
		return g.receive(sess, repo)
	}
	r, err := g.pool.Open(repo.Path)
	if err != nil {
		log.Error("opening repository", "name", name, "error", err)
		return errNotFound
	}
	watch := watchGit(sess, g.idle)
	defer watch.done()
	if err := r.UploadPack(ctx, watch.in(sess), watch.out(stdout{sess}), gitProtocol(sess.Environ())); err != nil {
		// The client may be halfway through a pack, so it is told only
		// that the fetch failed; why goes to the log.
		log.Error("serving upload-pack", "name", name, "error", err)
		return errors.New("fetch failed")
	}
	return nil
}

// receive receives a push to repo, with the repository to itself (see
// repos.Manager.Write): no other push meanwhile, nor its deletion. If refs
// changed, however far it got, its LastUpdate is now, and the plugins are
// told.
func (g *Server) receive(sess ssh.Session, repo metadata.Repo) error {
	ctx := sess.Context()
	var check git.RefCheck
	if g.plugins != nil {
		check = func(u git.RefUpdate) error { return g.plugins.PreReceive(ctx, repo, u) }
	}
	var pushErr error
	err := g.write.Write(ctx, repo, func(r *git.Repository) (bool, error) {
		before, err := r.Refs(ctx)
		if err != nil {
			return false, err
		}
		watch := watchGit(sess, g.idle)
		defer watch.done()
		pushErr = r.ReceivePackChecked(ctx, watch.in(sess), watch.out(stdout{sess}), gitProtocol(sess.Environ()), check)
		after, err := r.Refs(context.WithoutCancel(ctx))
		return err != nil || !maps.Equal(before, after), errors.Join(pushErr, err)
	})
	switch {
	case err == nil:
		return nil
	case errors.Is(err, metadata.ErrNotFound) && pushErr == nil:
		return errNotFound // deleted while waiting
	case pushErr == nil:
		// Pushed: what failed was recording it.
		log.Error("recording a push", "name", repo.Name, "error", err)
		return nil
	}
	// The client was told what became of each ref it pushed, if it got that
	// far; why the push failed goes to the log.
	log.Error("serving receive-pack", "name", repo.Name, "error", err)
	return errors.New("push failed")
}

// gitProtocol is the GIT_PROTOCOL a client sent, which selects the protocol
// version; empty means version 0.
func gitProtocol(environ []string) string {
	var proto string
	for _, kv := range environ {
		if v, ok := strings.CutPrefix(kv, "GIT_PROTOCOL="); ok {
			proto = v
		}
	}
	return proto
}

// stdout is a session's output as an io.WriteCloser: closing it sends EOF,
// which ends the exchange for the client, and leaves the session open to
// report its exit status.
type stdout struct{ ssh.Session }

func (s stdout) Close() error { return s.CloseWrite() }
