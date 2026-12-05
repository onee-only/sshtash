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
// once, and how long it may stay without any running. A session runs once
// it asks for a shell or a command: one only open is no session the
// connection may stay for, nor one that may be held open unasked.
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

// startKey is a session context's key for the func that tells its
// connection the session runs.
type startKey struct{}

// connSessions are a connection's sessions.
type connSessions struct {
	conn    net.Conn
	mu      sync.Mutex
	open    int         // sessions open
	running int         // of them, those that run
	timer   *time.Timer // closes the connection while no session runs
	closed  bool        // the connection is: the timer is not set again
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
// sessionContext), their requests limited (see limitedChannel).
func (c *conns) handle(srv *ssh.Server, conn *gossh.ServerConn, ch gossh.NewChannel, ctx ssh.Context) {
	sctx := newSessionContext(ctx)
	defer sctx.cancel()
	s, _ := ctx.Value(connKey{}).(*connSessions)
	if s != nil {
		s.mu.Lock()
		if c.max > 0 && s.open >= c.max {
			s.mu.Unlock()
			_ = ch.Reject(gossh.ResourceShortage, "too many sessions on one connection")
			return
		}
		s.open++
		s.mu.Unlock()
		var once sync.Once
		started := false
		sctx.SetValue(startKey{}, func() {
			once.Do(func() {
				s.mu.Lock()
				defer s.mu.Unlock()
				started = true
				if s.running++; s.timer != nil {
					s.timer.Stop()
				}
			})
		})
		defer func() {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.open--
			if started {
				if s.running--; s.running == 0 && s.timer != nil && !s.closed {
					s.timer.Reset(c.idle)
				}
			}
		}()
	}
	ssh.DefaultSessionHandler(srv, conn, limitedChannel{ch}, sctx)
}

// started tells sess's connection it runs: it asked for a shell or a
// command (see ssh.Server.SessionRequestCallback). It is let.
func started(sess ssh.Session, _ string) bool {
	if f, ok := sess.Context().Value(startKey{}).(func()); ok {
		f()
	}
	return true
}

// A session may set at most maxEnv variables, each of at most maxEnvSize
// bytes: more are refused.
const (
	maxEnv     = 64
	maxEnvSize = 4 << 10
)

// limitedChannel is a session channel whose requests to set variables
// are limited: the ssh package keeps every one.
type limitedChannel struct{ gossh.NewChannel }

func (c limitedChannel) Accept() (gossh.Channel, <-chan *gossh.Request, error) {
	ch, reqs, err := c.NewChannel.Accept()
	if err != nil {
		return ch, reqs, err
	}
	out := make(chan *gossh.Request)
	go func() {
		defer close(out)
		env := 0
		for r := range reqs {
			if r.Type == "env" {
				if env++; env > maxEnv || len(r.Payload) > maxEnvSize {
					if r.WantReply {
						_ = r.Reply(false, nil)
					}
					continue
				}
			}
			out <- r
		}
	}()
	return ch, out, nil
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
