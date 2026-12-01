// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"context"
	"net"
	"sync"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"
)

// conns keeps the sessions of each connection: how many it may have open at
// once, and how long it may stay without any.
type conns struct {
	// max is how many sessions a connection may have open at once; zero is
	// no limit.
	max int
	// idle is how long a connection may go without a session before it is
	// closed; zero lets it stay.
	idle time.Duration
}

// connKey is the connection context's key for its *connSessions.
type connKey struct{}

// connSessions are a connection's sessions.
type connSessions struct {
	conn   net.Conn
	mu     sync.Mutex
	open   int
	timer  *time.Timer // closes the connection while it has no session
	closed bool        // the connection is: the timer is not set again
}

// track starts keeping conn's sessions, in its context ctx. A connection
// is given twice idle at first: to finish its handshake, then to open a
// session. Its timer stops as it closes (as ctx is done).
func (c *conns) track(ctx ssh.Context, conn net.Conn) {
	s := &connSessions{conn: conn}
	if c.idle > 0 {
		s.timer = time.AfterFunc(2*c.idle, func() {
			log.Info("connection closed: no session", "remote", conn.RemoteAddr(), "after", c.idle)
			_ = conn.Close()
		})
		context.AfterFunc(ctx, func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.closed = true
			s.timer.Stop()
		})
	}
	ctx.SetValue(connKey{}, s)
}

// handle is the handler of session channels: it refuses one over the
// limit, and runs the others, each in a context of its own (see
// sessionContext).
func (c *conns) handle(srv *ssh.Server, conn *gossh.ServerConn, ch gossh.NewChannel, ctx ssh.Context) {
	s, _ := ctx.Value(connKey{}).(*connSessions)
	if s != nil {
		s.mu.Lock()
		if c.max > 0 && s.open >= c.max {
			s.mu.Unlock()
			_ = ch.Reject(gossh.ResourceShortage, "too many sessions on one connection")
			return
		}
		s.open++
		if s.timer != nil {
			s.timer.Stop()
		}
		s.mu.Unlock()
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			if s.open--; s.open == 0 && s.timer != nil && !s.closed {
				s.timer.Reset(c.idle)
			}
		}()
	}
	sctx := newSessionContext(ctx)
	defer sctx.cancel()
	ssh.DefaultSessionHandler(srv, conn, ch, sctx)
}

// sessionContext is a session's context. The ssh package gives every
// session of a connection the connection's context: one that ends only with
// the connection, and whose values the sessions would overwrite each
// other's in. This one ends with the session, and holds the values the
// session sets; it reads the connection's beyond them.
type sessionContext struct {
	ssh.Context // the connection's
	ctx         context.Context
	cancel      context.CancelFunc

	mu     sync.Mutex
	values map[any]any
}

func newSessionContext(conn ssh.Context) *sessionContext {
	ctx, cancel := context.WithCancel(conn)
	return &sessionContext{Context: conn, ctx: ctx, cancel: cancel, values: map[any]any{}}
}

func (s *sessionContext) Deadline() (time.Time, bool) { return s.ctx.Deadline() }
func (s *sessionContext) Done() <-chan struct{}       { return s.ctx.Done() }
func (s *sessionContext) Err() error                  { return s.ctx.Err() }

func (s *sessionContext) Value(key any) any {
	s.mu.Lock()
	v, ok := s.values[key]
	s.mu.Unlock()
	if ok {
		return v
	}
	return s.Context.Value(key)
}

func (s *sessionContext) SetValue(key, value any) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.values[key] = value
}
