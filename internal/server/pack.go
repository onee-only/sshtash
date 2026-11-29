// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"context"
	"errors"
	"fmt"
	"path"
	"strings"
	"sync"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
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
	// wait for them to be done with the catalog (see Server.Shutdown).
	running sync.WaitGroup
	// plugins check pushes, and are told of them; nil for none.
	plugins Plugins
}

// errNotFound is what a client is told of a repository it cannot have, so it
// cannot tell one that is not catalogued from one that failed to open, or
// from one that is private.
var errNotFound = errors.New("repository not found")

// serve runs the git command cmd. Its error is what the client is told.
func (g *gitServer) serve(sess ssh.Session, cmd []string) error {
	g.running.Add(1)
	defer g.running.Done()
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
		// One push at a time; nor while the repository is deleted.
		unlock, err := g.pool.Lock(ctx, repo.Path)
		if err != nil {
			return errors.New("push failed")
		}
		defer unlock()
		if now, err := g.repos.Get(ctx, name); err != nil || now.Path != repo.Path {
			return errNotFound // deleted while waiting
		}
	}
	r, err := g.pool.Open(repo.Path)
	if err != nil {
		log.Error("opening repository", "name", name, "error", err)
		return errNotFound
	}

	proto := gitProtocol(sess.Environ())
	watch := watchGit(sess, g.idle)
	defer watch.done()
	in, out := watch.in(sess), watch.out(stdout{sess})
	if !push {
		if err := r.UploadPack(ctx, in, out, proto); err != nil {
			// The client may be halfway through a pack, so it is told only
			// that the fetch failed; why goes to the log.
			log.Error("serving upload-pack", "name", name, "error", err)
			return errors.New("fetch failed")
		}
		return nil
	}

	var check git.RefCheck
	if g.plugins != nil {
		check = func(u git.RefUpdate) error { return g.plugins.PreReceive(ctx, repo, u) }
		// However far it got, the push may have changed refs.
		defer g.plugins.Changed(repo.Path)
	}
	if err := r.ReceivePackChecked(ctx, in, out, proto, check); err != nil {
		// The client was told what became of each ref it pushed, if it
		// got that far; why the push failed goes to the log.
		log.Error("serving receive-pack", "name", name, "error", err)
		return errors.New("push failed")
	}
	g.touch(ctx, name)
	return nil
}

// touch records that the repository named name was pushed to, now. The
// catalog is changed even if the client has gone already: the push has
// happened.
func (g *gitServer) touch(ctx context.Context, name string) {
	ctx = context.WithoutCancel(ctx)
	_, err := g.repos.Modify(ctx, name, func(r metadata.Repo) (metadata.Repo, error) {
		r.LastUpdate = time.Now()
		return r, nil
	})
	if err != nil {
		log.Error("recording a push", "name", name, "error", err)
	}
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
