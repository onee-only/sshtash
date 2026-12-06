// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package conn

import (
	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/utils/slots"
)

// Authenticate lets every client in: one with a public key by it, which
// makes it the admin if the key is the admin's (see Identify), and one
// without by keyboard-interactive authentication that asks nothing, as
// anonymous.
//
// Every key is taken, not only the admin's: a client refused one tries its
// next, but one in batch mode (ssh -o BatchMode=yes, as scripts run it)
// never falls back to keyboard-interactive, so refusing the keys of everyone
// but the admin would shut out anonymous clients that have keys. A client
// is let in with the first key it offers, so the admin picks theirs with
// IdentitiesOnly. A client in batch mode without a key cannot get in.
func Authenticate(srv *ssh.Server) error {
	srv.PublicKeyHandler = func(ssh.Context, ssh.PublicKey) bool { return true }
	srv.KeyboardInteractiveHandler = func(ssh.Context, gossh.KeyboardInteractiveChallenge) bool { return true }
	return nil
}

// adminKey is the session context's key for whether the client is the
// admin, a bool.
type adminKey struct{}

// IsAdmin reports whether the client of the session ctx is the admin, as
// Identify found.
func IsAdmin(ctx ssh.Context) bool {
	admin, _ := ctx.Value(adminKey{}).(bool)
	return admin
}

// Identify finds whether the session's client is the admin, by policy: by
// the key it authenticated with, or by the address it connects from. The
// sessions after it ask IsAdmin.
func Identify(policy *access.Policy) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			key := sess.PublicKey()
			byKey := policy.AdminKey(key)
			byAddr := policy.AdminAddr(remoteIP(sess.RemoteAddr()))
			sess.Context().SetValue(adminKey{}, byKey || byAddr)
			if byKey || byAddr {
				// Fetches, files and the screens' blames and diffs: the
				// admin's are never all held up behind anonymous ones.
				sess.Context().SetValue(slots.ReservedKey{}, true)
			}

			// The user and the command are the client's to choose: the
			// logger quotes them, so that they cannot pass for log lines.
			fields := []any{"remote", sess.RemoteAddr(), "user", sess.User(), "command", sess.RawCommand(), "admin", byKey || byAddr}
			if key != nil {
				fields = append(fields, "key", gossh.FingerprintSHA256(key))
			}
			switch {
			case byKey:
				fields = append(fields, "by", "key")
			case byAddr:
				fields = append(fields, "by", "address")
			}
			log.Info("session", fields...)
			next(sess)
		}
	}
}
