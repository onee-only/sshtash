// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package conn

import (
	"context"
	"net"
	"testing"
	"time"

	"charm.land/ssh"

	"github.com/onee-only/sshtash/internal/server/conn/access"
)

// TestRemoteIP checks the address a connection is from is its IP.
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
	l := NewLimit(0, 2, admin)
	accepted := func(ip string) bool { return l.Accept(nil, fakeConn{addr: tcp(ip)}) != nil }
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
	full := NewLimit(1, 0, admin)
	full.Accept(nil, fakeConn{addr: tcp("192.0.2.1")})
	if full.Accept(nil, fakeConn{addr: tcp("192.0.2.2")}) != nil {
		t.Error("over the limit, another was let in")
	}
	if full.Accept(nil, fakeConn{addr: tcp("192.0.2.9")}) == nil {
		t.Error("over the limit, the admin was kept out")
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
