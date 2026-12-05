// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"context"
	"fmt"
	"io"
	"net"
	"strings"
	"testing"
	"time"

	"charm.land/ssh"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/access"
)

// TestHandshakeTimeout checks a client that does not finish the handshake
// in time is cut.
func TestHandshakeTimeout(t *testing.T) {
	f := serve(t, Options{HandshakeTimeout: 100 * time.Millisecond})
	conn, err := net.Dial("tcp", f.addr)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
	// The server sends its version, then waits for the client's, which never
	// comes, until it gives up.
	begun := time.Now()
	if _, err := io.Copy(io.Discard, conn); err != nil {
		t.Fatalf("the connection was not closed: %v", err)
	}
	if d := time.Since(begun); d > 2*time.Second {
		t.Errorf("cut after %v", d)
	}
}

// TestConnLimit checks connections over a limit are refused, and that a
// connection closed makes room for another.
func TestConnLimit(t *testing.T) {
	for _, opts := range []Options{{MaxConns: 2}, {MaxConnsPerAddr: 2}, {MaxConns: 2, MaxConnsPerAddr: 3}} {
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

func TestRemoteIP(t *testing.T) {
	for _, tc := range []struct {
		addr net.Addr
		want string
	}{
		{&net.TCPAddr{IP: net.ParseIP("192.0.2.1"), Port: 22}, "192.0.2.1"},
		{&net.TCPAddr{IP: net.ParseIP("::ffff:192.0.2.1"), Port: 22}, "192.0.2.1"},
		{&net.TCPAddr{IP: net.ParseIP("2001:db8::1"), Port: 22}, "2001:db8::1"},
		{&net.UnixAddr{Name: "sock", Net: "unix"}, "invalid IP"},
	} {
		if got := remoteIP(tc.addr).String(); got != tc.want {
			t.Errorf("remoteIP(%v) = %s, want %s", tc.addr, got, tc.want)
		}
	}
}

// fakeConn is a connection from addr.
type fakeConn struct {
	net.Conn
	addr net.Addr
}

func (c fakeConn) RemoteAddr() net.Addr { return c.addr }
func (fakeConn) Close() error           { return nil }

func tcp(ip string) net.Addr { return &net.TCPAddr{IP: net.ParseIP(ip), Port: 22} }

// TestConnLimitGroups checks an IPv6 address is counted with its /64, an
// IPv4 one alone, and the admin's addresses not at all.
func TestConnLimitGroups(t *testing.T) {
	admin, err := access.New(nil, []string{"192.0.2.9", "2001:db8:9::/48"})
	if err != nil {
		t.Fatal(err)
	}
	l := newConnLimit(0, 2, admin)
	accepted := func(ip string) bool { return l.accept(nil, fakeConn{addr: tcp(ip)}) != nil }
	for _, c := range []struct {
		ip   string
		want bool
	}{
		{"2001:db8:1:1::1", true},
		{"2001:db8:1:1::2", true},
		{"2001:db8:1:1:ffff::3", false}, // the same /64, a third time
		{"2001:db8:1:2::1", true},       // another /64
		{"192.0.2.1", true},
		{"192.0.2.2", true},
		{"192.0.2.1", true},
		{"192.0.2.1", false},
	} {
		if got := accepted(c.ip); got != c.want {
			t.Errorf("%s accepted %v, want %v", c.ip, got, c.want)
		}
	}
	for range 5 {
		if !accepted("192.0.2.9") || !accepted("2001:db8:9:1::1") {
			t.Fatal("the admin's address was counted")
		}
	}
	if l.open != 6 {
		t.Errorf("%d counted open, want 6", l.open)
	}
	full := newConnLimit(1, 0, admin)
	full.accept(nil, fakeConn{addr: tcp("192.0.2.1")})
	if full.accept(nil, fakeConn{addr: tcp("192.0.2.2")}) != nil {
		t.Error("over the limit, another was let in")
	}
	if full.accept(nil, fakeConn{addr: tcp("192.0.2.9")}) == nil {
		t.Error("over the limit, the admin was kept out")
	}
}

// TestSessionsPerConn checks a connection opens sessions up to the limit,
// and one more once one ends.
func TestSessionsPerConn(t *testing.T) {
	f := startWith(t, func(o *Options) { o.MaxSessionsPerConn = 2 })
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
	f := startWith(t, func(o *Options) { o.SessionlessTimeout = idle })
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
	for i := range maxEnv {
		if err := s.Setenv(fmt.Sprintf("V%d", i), "x"); err != nil {
			t.Fatalf("variable %d: %v", i, err)
		}
	}
	if err := s.Setenv("ONE_MORE", "x"); err == nil {
		t.Error("a variable over the limit was set")
	}
	s2, _ := f.session(t, anonymous)
	if err := s2.Setenv("BIG", strings.Repeat("x", maxEnvSize)); err == nil {
		t.Error("a variable over its size was set")
	}
}

// TestSessionContext checks a session's context ends with it, not with its
// connection, and keeps the values set in it to itself.
func TestSessionContext(t *testing.T) {
	conn := &fakeSSHContext{parent: context.Background(), values: map[any]any{"conn": 1}}
	a, b := newSessionContext(conn), newSessionContext(conn)
	a.SetValue("k", "a")
	b.SetValue("k", "b")
	if a.Value("k") != "a" || b.Value("k") != "b" || a.Value("conn") != 1 {
		t.Errorf("values a %v b %v conn %v", a.Value("k"), b.Value("k"), a.Value("conn"))
	}
	a.cancel()
	if a.Err() == nil || b.Err() != nil {
		t.Errorf("a ended: %v, b: %v; want a alone", a.Err(), b.Err())
	}
	select {
	case <-a.Done():
	default:
		t.Error("a's Done is open")
	}
}

// fakeSSHContext is a connection's context with values.
type fakeSSHContext struct {
	ssh.Context // not used
	parent      context.Context
	values      map[any]any
}

func (c *fakeSSHContext) Value(k any) any             { return c.values[k] }
func (c *fakeSSHContext) Done() <-chan struct{}       { return c.parent.Done() }
func (c *fakeSSHContext) Err() error                  { return c.parent.Err() }
func (c *fakeSSHContext) Deadline() (time.Time, bool) { return c.parent.Deadline() }
