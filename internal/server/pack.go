// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"path"
	"strings"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/tasks"
)

// gitCommands serves the git commands a client runs over SSH, against the
// repository their argument names: git-upload-pack, for clone, fetch and
// ls-remote, and git-receive-pack, for push, the admin's alone. The other git
// services are refused, and any other session goes on to next.
func gitCommands(g *gitServer) wish.Middleware {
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

// gitServer serves git commands.
type gitServer struct {
	repos *metadata.Service
	pool  *git.Pool // opens the repositories, and serializes pushes to each
	// idle is how long a command may go without data before it is ended
	// (see gitWatch); zero leaves it.
	idle time.Duration
	// running counts the commands being served, so that the server can
	// wait for them to be done with the catalog, and start no more (see
	// Server.Shutdown).
	running tasks.Group
	// plugins check pushes; nil for none.
	plugins Plugins
	// write has a push change a repository: alone, telling the plugins.
	write *repos.Manager
}

// errNotFound is what a client is told of a repository it cannot have, so it
// cannot tell one that is not catalogued from one that failed to open, or
// from one that is private.
var errNotFound = errors.New("repository not found")

// errClosing is what a client is told of a command it asks for as the
// server shuts down.
var errClosing = errors.New("the server is shutting down")

// serve runs the git command cmd. Its error is what the client is told.
func (g *gitServer) serve(sess ssh.Session, cmd []string) error {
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
	admin := isAdmin(ctx)
	name := repoName(cmd[1])
	repo, err := g.repos.Get(ctx, name)
	if err != nil {
		if !errors.Is(err, metadata.ErrNotFound) {
			log.Error("looking up repository", "name", name, "error", err)
		}
		return errNotFound
	}
	// To anyone but the admin, a private repository does not exist.
	if repo.Private && !admin {
		return errNotFound
	}
	if push && !admin {
		return errors.New("only the admin may push")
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
func (g *gitServer) receive(sess ssh.Session, repo metadata.Repo) error {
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

// repoName is the catalog name a client's repository argument stands for:
// "/team/project.git", "team/project.git" and "team/project" all name
// "team/project". Dot segments are resolved within the name, so none can
// escape it; it is looked up in the catalog, not on a filesystem, either way.
func repoName(arg string) string {
	name := strings.TrimPrefix(path.Clean("/"+arg), "/")
	return strings.TrimSuffix(name, ".git")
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
