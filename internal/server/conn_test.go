// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"io"
	"net"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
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

// dial connects to the server as an anonymous client, or fails.
func (f *fixture) dial() (*gossh.Client, error) {
	return gossh.Dial("tcp", f.addr, &gossh.ClientConfig{
		User:            "test",
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
		Timeout:         5 * time.Second,
	})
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
