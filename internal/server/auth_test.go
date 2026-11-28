// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"io"
	"testing"

	"charm.land/ssh"
	"charm.land/wish/v2/testsession"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/access"
)

// whoami runs a server that tells each client whether it is the admin, by
// policy, and returns its address.
func whoami(t *testing.T, policy *access.Policy) string {
	t.Helper()
	srv := &ssh.Server{Handler: identify(policy)(func(sess ssh.Session) {
		who := "anonymous"
		if isAdmin(sess.Context()) {
			who = "admin"
		}
		_, _ = io.WriteString(sess, who)
	})}
	if err := authenticate(srv); err != nil {
		t.Fatal(err)
	}
	return testsession.Listen(t, srv)
}

// who is what the server at addr says the client authenticating with auth
// is.
func who(t *testing.T, addr string, auth ...gossh.AuthMethod) string {
	t.Helper()
	sess, err := testsession.NewClientSession(t, addr, &gossh.ClientConfig{
		User:            "test",
		Auth:            auth,
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
	})
	if err != nil {
		t.Fatalf("connecting: %v", err)
	}
	out, err := sess.Output("")
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	return string(out)
}

// TestIdentify checks who is the admin: a client with an admin key, or one
// from an admin address; and that everyone else gets in anonymously, with a
// key or without.
func TestIdentify(t *testing.T) {
	admin, other := newClientKey(t), newClientKey(t)

	byKey, err := access.New([]string{admin.line}, nil)
	if err != nil {
		t.Fatal(err)
	}
	addr := whoami(t, byKey)
	for _, c := range []struct {
		name string
		auth []gossh.AuthMethod
		want string
	}{
		{"the admin key", []gossh.AuthMethod{admin.auth()}, "admin"},
		{"another key", []gossh.AuthMethod{other.auth()}, "anonymous"},
		{"no key", []gossh.AuthMethod{anonymous}, "anonymous"},
		// A client is let in with the first key it offers.
		{"another key, then the admin's", []gossh.AuthMethod{gossh.PublicKeys(other.signer, admin.signer)}, "anonymous"},
		{"the admin key, then another", []gossh.AuthMethod{gossh.PublicKeys(admin.signer, other.signer)}, "admin"},
	} {
		if got := who(t, addr, c.auth...); got != c.want {
			t.Errorf("by key, with %s: %s, want %s", c.name, got, c.want)
		}
	}

	// The test's clients connect from 127.0.0.1.
	byAddr, err := access.New(nil, []string{"127.0.0.0/8"})
	if err != nil {
		t.Fatal(err)
	}
	addr = whoami(t, byAddr)
	for _, auth := range []gossh.AuthMethod{anonymous, other.auth()} {
		if got := who(t, addr, auth); got != "admin" {
			t.Errorf("from an admin address: %s, want admin", got)
		}
	}
	elsewhere, err := access.New([]string{admin.line}, []string{"192.0.2.0/24"})
	if err != nil {
		t.Fatal(err)
	}
	if got := who(t, whoami(t, elsewhere), anonymous); got != "anonymous" {
		t.Errorf("from another address: %s, want anonymous", got)
	}
	if got := who(t, whoami(t, nil), admin.auth()); got != "anonymous" {
		t.Errorf("without a policy: %s, want anonymous", got)
	}
}
