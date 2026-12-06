// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"context"
	"net"
	"path/filepath"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// serve is a Server of nothing, serving: as a client gets in. (The server
// as it serves is tests/server's to check.)
func serve(t *testing.T) *Server {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	srv, err := New(Options{HostKeyPath: filepath.Join(t.TempDir(), "host_ed25519")})
	if err != nil {
		t.Fatal(err)
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	cfg := &gossh.ClientConfig{
		User: "test",
		Auth: []gossh.AuthMethod{gossh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) {
			return nil, nil
		})},
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
	}
	// Serving, once a client gets in: a Shutdown or Close before Serve has
	// begun races with it in the ssh package.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := gossh.Dial("tcp", l.Addr().String(), cfg)
		if err == nil {
			_ = c.Close()
			return srv
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server does not serve: %v", err)
		}
	}
}

// TestStopWaitsForGit checks Shutdown and Close return only once the git
// commands are done, so that the catalog they record pushes in is not
// closed under them, and start none meanwhile.
func TestStopWaitsForGit(t *testing.T) {
	for name, stop := range map[string]func(*Server) error{
		"Shutdown": func(s *Server) error {
			ctx, cancel := context.WithTimeout(context.Background(), 50*time.Millisecond)
			defer cancel()
			return s.Shutdown(ctx)
		},
		"Close": (*Server).Close,
	} {
		t.Run(name, func(t *testing.T) {
			srv := serve(t)
			end, _ := srv.running.Start() // as a command still recording its push
			stopped := make(chan struct{})
			go func() { _ = stop(srv); close(stopped) }()
			// Stopping, once no command may start: it waits then.
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				started, ok := srv.running.Start()
				if !ok {
					break
				}
				started()
				if time.Now().After(deadline) {
					t.Fatalf("a command may start as %s waits", name)
				}
			}
			select {
			case <-stopped:
				t.Errorf("%s returned with a command running", name)
			case <-time.After(50 * time.Millisecond):
			}
			end()
			select {
			case <-stopped:
			case <-time.After(5 * time.Second):
				t.Errorf("%s did not return once the command was done", name)
			}
		})
	}
}
