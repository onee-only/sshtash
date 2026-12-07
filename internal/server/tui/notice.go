// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package tui

import (
	"sync/atomic"
	"time"

	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/utils/units"
)

// failedKey is the session's context key for the *failure of its TUI.
type failedKey struct{}

// Notice tells a client whose TUI ended for being idle, timeout without a
// key pressed, or for failing, why, once the terminal is back to what it
// was.
func Notice(timeout time.Duration) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			next(sess)
			// The terminal is the client's again, without the TUI's
			// translation of newlines.
			ctx := sess.Context()
			if f, _ := ctx.Value(failedKey{}).(*failure); f != nil && f.Failed() {
				wish.Print(sess, "sshtash: closed on an error, which the server's log has\r\n")
				return
			}
			if idled, _ := ctx.Value(idledKey{}).(*atomic.Bool); idled != nil && idled.Load() {
				wish.Print(sess, "sshtash: closed after "+units.Duration(timeout).String()+" without a key pressed\r\n")
			}
		}
	}
}
