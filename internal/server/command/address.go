// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package command

import (
	"errors"
	"fmt"
	"strings"

	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/server/conn"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// targetKey is the session's context key of where its TUI opens: the
// *address.Target its command asks for.
type targetKey struct{}

// Target is where the TUI of the session ctx opens, as its command asks
// (see Addresses); nil for its start.
func Target(ctx ssh.Context) *address.Target {
	t, _ := ctx.Value(targetKey{}).(*address.Target)
	return t
}

// Addresses serves a session whose command is an address (see package
// address) and is not a git command's. With a terminal, the TUI opens
// where it says: next is given the session, with the Target in its
// context. Without one, what it names is written as it is, if --raw asks
// for it; else the client is told how to ask for either. A session with no
// command goes on to next.
//
// A terminal session cannot have it raw: what it is written has every
// "\n" made "\r\n" (see ssh.NewPtyWriter).
func (g *Server) Addresses(cloneAddr string) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			if sess.RawCommand() == "" {
				next(sess)
				return
			}
			t, err := address.Parse(sess.Command())
			if err != nil {
				wish.Errorln(sess, "sshtash: "+err.Error())
				_ = sess.Exit(2)
				return
			}
			_, _, terminal := sess.Pty()
			switch {
			case terminal && t.Raw:
				wish.Errorln(sess, "sshtash: --raw is written as it is, which a terminal session cannot have: leave out -t (or add -T)")
				_ = sess.Exit(2)
			case !terminal && !t.Raw:
				wish.Errorln(sess, noTerminal(t, cloneAddr))
				_ = sess.Exit(1)
			case t.Raw:
				if err := g.raw(sess, t); err != nil {
					wish.Errorln(sess, "sshtash: "+err.Error())
					_ = sess.Exit(1)
					return
				}
				_ = sess.Exit(0)
			default:
				sess.Context().SetValue(targetKey{}, &t)
				next(sess)
			}
		}
	}
}

// noTerminal tells a client that asked for t to be shown, without a
// terminal, how to have it: shown, in one, or raw.
func noTerminal(t address.Target, cloneAddr string) string {
	shown := strings.Join(t.Args(), " ")
	if cloneAddr == "" {
		return "sshtash: showing " + shown + " needs a terminal, and your client asked for none: ask for one (with OpenSSH, -t), or have it raw with --raw"
	}
	raw := t
	raw.Raw = true
	return "sshtash: showing " + shown + " needs a terminal, and your client asked for none.\n" +
		"With OpenSSH, ask for one with -t, or have it raw with --raw:\n" +
		"  " + t.Command(cloneAddr) + "\n" +
		"  " + raw.Command(cloneAddr)
}

// raw writes what t names as it is, to the session: a file's bytes, a
// directory's entries' names, one a line (a directory's with a "/" after
// it), or a plugin's item as the plugin writes it. Its error is what the
// client is told, after what was written.
func (g *Server) raw(sess ssh.Session, t address.Target) error {
	end, ok := g.running.Start()
	if !ok {
		return errClosing
	}
	defer end()
	ctx := sess.Context()
	admin := conn.IsAdmin(ctx)
	repo, err := g.repos.Visible(ctx, t.Repo, admin)
	if err != nil {
		if !errors.Is(err, metadata.ErrNotFound) {
			log.Error("looking up repository", "name", t.Repo, "error", err)
		}
		return errNotFound
	}
	// Watched from now, as a fetch is: a client kept waiting for its turn
	// is told the server is busy.
	watch := watchGit(sess, g.idle)
	defer watch.done()
	// Written at the client's pace, as a fetch is: as many at once.
	release, err := g.pool.Fetches().Acquire(ctx)
	if err != nil {
		if ctx.Err() != nil {
			return nil // the watch ended the session, and said why
		}
		return err
	}
	defer release()

	// Not closed: an error is written after it, and the session's end
	// ends it.
	out := watch.out(stdout{sess})

	if !t.Item.IsZero() {
		err := plugin.ErrNotMine
		if g.plugins != nil {
			err = g.plugins.Export(ctx, repo, access.Viewer{Admin: admin}, t.Item, out)
		}
		if errors.Is(err, plugin.ErrNotMine) {
			return fmt.Errorf("%s:%d: nothing has that number", repo.Name, t.Item.Num)
		}
		return err
	}

	r, err := g.pool.Open(repo.Path)
	if err != nil {
		log.Error("opening repository", "name", repo.Name, "error", err)
		return errNotFound
	}
	rev := "HEAD"
	if t.Rev != "" {
		ref, err := git.FindRev(ctx, r, t.Rev)
		switch {
		case errors.Is(err, git.ErrResolve):
			return fmt.Errorf("%s: no such revision", t.Rev)
		case errors.Is(err, git.ErrAmbiguous):
			return fmt.Errorf("%s: the prefix of more than one commit's hash", t.Rev)
		case err != nil:
			return err
		}
		rev = ref.Full
	}
	c, err := r.Commit(ctx, rev)
	if err != nil {
		if t.Rev == "" {
			return fmt.Errorf("%s has no commits", repo.Name)
		}
		return err
	}
	e, err := git.Locate(ctx, r, c.Hash, t.Path)
	switch {
	case errors.Is(err, git.ErrPathNotFound):
		return fmt.Errorf("%s: no such path at %s", t.Path, git.ShortHash(c.Hash))
	case err != nil:
		return err
	}
	switch e.Kind {
	case git.EntryDir:
		entries, err := r.Tree(ctx, c.Hash, t.Path)
		if err != nil {
			return err
		}
		var b strings.Builder
		for _, e := range entries {
			b.WriteString(e.Name)
			if e.Kind == git.EntryDir {
				b.WriteByte('/')
			}
			b.WriteByte('\n')
		}
		_, err = out.Write([]byte(b.String()))
		return err
	case git.EntrySubmodule:
		return fmt.Errorf("%s is a submodule, at %s", t.Path, e.Hash)
	}
	return r.WriteBlob(ctx, e.Hash, out)
}
