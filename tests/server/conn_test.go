// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/server"
	"github.com/onee-only/sshtash/internal/server/conn"
)

// TestHandshakeTimeout checks a client that does not finish the handshake
// in time is cut.
func TestHandshakeTimeout(t *testing.T) {
	f := serve(t, server.Options{HandshakeTimeout: 100 * time.Millisecond})
	conn, err := net.Dial("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	// The server sends its version, then waits for the client's, which never
	// comes, until it gives up: the connection ends before its deadline.
	_ = conn.SetDeadline(time.Now().Add(time.Minute))
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatalf("the connection was not closed: %v", err)
	}
}

// TestConnLimit checks connections over a limit are refused, and that a
// connection closed makes room for another.
func TestConnLimit(t *testing.T) {
	for _, opts := range []server.Options{{MaxConns: 2}, {MaxConnsPerAddr: 2}, {MaxConns: 2, MaxConnsPerAddr: 3}} {
		f := serve(t, opts)
		var clients []*gossh.Client
		for range 2 {
			c, err := f.dial()
			if err != nil {
				t.Fatalf("%+v: a connection under the limit: %v", opts, err)
			}
			clients = append(clients, c)
		}
		if c, err := f.dial(); err == nil {
			_ = c.Close()
			t.Fatalf("%+v: a third connection was let in", opts)
		}

		_ = clients[0].Close()
		deadline := time.Now().Add(5 * time.Second)
		for {
			c, err := f.dial()
			if err == nil {
				clients[0] = c
				break
			}
			if time.Now().After(deadline) {
				t.Fatalf("%+v: a closed connection made no room: %v", opts, err)
			}
			time.Sleep(10 * time.Millisecond)
		}
		for _, c := range clients {
			_ = c.Close()
		}
	}
}

// TestSessionsPerConn checks a connection opens sessions up to the limit,
// and one more once one ends.
func TestSessionsPerConn(t *testing.T) {
	f := startWith(t, func(o *server.Options) { o.MaxSessionsPerConn = 2 })
	c, err := f.dial(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	var open []*gossh.Session
	for range 2 {
		s, err := c.NewSession()
		if err != nil {
			t.Fatalf("a session under the limit: %v", err)
		}
		open = append(open, s)
	}
	if s, err := c.NewSession(); err == nil {
		_ = s.Close()
		t.Fatal("a third session was opened")
	}
	_ = open[0].Close()
	deadline := time.Now().Add(5 * time.Second)
	for {
		s, err := c.NewSession()
		if err == nil {
			_ = s.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("a session ended made no room: %v", err)
		}
		time.Sleep(10 * time.Millisecond)
	}
}

// TestSessionlessConn checks a connection that opens no session is closed,
// as is one whose sessions have ended; one with a session open is not.
func TestSessionlessConn(t *testing.T) {
	const idle = 200 * time.Millisecond
	f := startWith(t, func(o *server.Options) { o.SessionlessTimeout = idle })
	closedWithin := func(c *gossh.Client, d time.Duration) bool {
		done := make(chan struct{})
		go func() { _ = c.Wait(); close(done) }()
		select {
		case <-done:
			return true
		case <-time.After(d):
			return false
		}
	}

	never, err := f.dial(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	if !closedWithin(never, 5*time.Second) {
		t.Error("a connection without a session stayed")
	}

	// A session open that asks for nothing is no session to stay for.
	unasked, err := f.dial(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = unasked.Close() }()
	if _, err := unasked.NewSession(); err != nil {
		t.Fatal(err)
	}
	if !closedWithin(unasked, 5*time.Second) {
		t.Error("a connection whose session asked for nothing stayed")
	}

	c, err := f.dial(anonymous)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	s, _ := openTUIOn(t, c)
	if closedWithin(c, 4*idle) {
		t.Fatal("closed with a session running")
	}
	_ = s.Close()
	if !closedWithin(c, 5*time.Second) {
		t.Error("a connection whose session ended stayed")
	}
}

// TestEnvLimit checks a session may set so many variables, and no more.
func TestEnvLimit(t *testing.T) {
	f := start(t)
	s, _ := f.session(t, anonymous)
	for i := range conn.MaxEnv {
		if err := s.Setenv(fmt.Sprintf("V%d", i), "x"); err != nil {
			t.Fatalf("variable %d: %v", i, err)
		}
	}
	if err := s.Setenv("ONE_MORE", "x"); err == nil {
		t.Error("a variable over the limit was set")
	}
	s2, _ := f.session(t, anonymous)
	if err := s2.Setenv("BIG", strings.Repeat("x", conn.MaxEnvSize)); err == nil {
		t.Error("a variable over its size was set")
	}
}
