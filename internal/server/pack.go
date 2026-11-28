// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"errors"
	"fmt"
	"path"
	"strings"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// uploadPack serves the git commands a client runs over SSH: git-upload-pack,
// for clone, fetch and ls-remote, against the repository its argument names.
// The other git services are refused, and any other session goes on to next.
func uploadPack(repos *metadata.Service, open func(metadata.Repo) (*git.Repository, error)) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			cmd := sess.Command()
			if len(cmd) == 0 || !strings.HasPrefix(cmd[0], "git-") {
				next(sess)
				return
			}
			if err := serveGit(sess, cmd, repos, open); err != nil {
				wish.Errorln(sess, "sshtash: "+err.Error())
				_ = sess.Exit(1)
				return
			}
			_ = sess.Exit(0)
		}
	}
}

// errNotFound is what a client is told of a repository it cannot have, so it
// cannot tell one that is not catalogued from one that failed to open.
var errNotFound = errors.New("repository not found")

// serveGit runs the git command cmd. Its error is what the client is told.
func serveGit(sess ssh.Session, cmd []string, repos *metadata.Service, open func(metadata.Repo) (*git.Repository, error)) error {
	switch cmd[0] {
	case "git-upload-pack":
	case "git-receive-pack":
		return errors.New("repositories are read-only")
	default:
		return fmt.Errorf("%s is not supported", cmd[0])
	}
	if len(cmd) != 2 {
		return errors.New("usage: git-upload-pack <repository>")
	}

	ctx := sess.Context()
	name := repoName(cmd[1])
	repo, err := repos.Get(ctx, name)
	if err != nil {
		if !errors.Is(err, metadata.ErrNotFound) {
			log.Error("looking up repository", "name", name, "error", err)
		}
		return errNotFound
	}
	// To anyone but the admin, a private repository does not exist.
	if repo.Private && !isAdmin(ctx) {
		return errNotFound
	}
	r, err := open(repo)
	if err != nil {
		log.Error("opening repository", "name", name, "error", err)
		return errNotFound
	}

	if err := r.UploadPack(ctx, sess, stdout{sess}, gitProtocol(sess.Environ())); err != nil {
		// The client may be halfway through a pack, so it is told only
		// that the fetch failed; why goes to the log.
		log.Error("serving upload-pack", "name", name, "error", err)
		return errors.New("fetch failed")
	}
	return nil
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
