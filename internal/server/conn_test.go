// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"io"
	"net"
	"testing"
	"time"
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
