// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package conn

import (
	"crypto/ed25519"
	"crypto/rand"
	"io"
	"strings"
	"testing"

	"charm.land/ssh"
	"charm.land/wish/v2/testsession"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/server/conn/access"
)

// whoami runs a server that tells each client whether it is the admin, by
// policy, and returns its address.
func whoami(t *testing.T, policy *access.Policy) string {
	t.Helper()
	srv := &ssh.Server{Handler: Identify(policy)(func(sess ssh.Session) {
		who := "anonymous"
		if IsAdmin(sess.Context()) {
			who = "admin"
		}
		_, _ = io.WriteString(sess, who)
	})}
	if err := Authenticate(srv); err != nil {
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

// recordingContext is an ssh.Context that records what is kept in it.
// Only what the auth handlers may use is there: anything else panics.
type recordingContext struct {
	ssh.Context
	perms *ssh.Permissions
	set   []any
}

func (c *recordingContext) SetValue(key, _ any) { c.set = append(c.set, key) }
func (c *recordingContext) Value(any) any       { return nil }
func (c *recordingContext) Permissions() *ssh.Permissions {
	return c.perms
}

// TestAuthKeepsNothing checks the auth handlers keep nothing of the key
// they are asked about: a client may ask about a key without proving it
// has it, then get in another way, and only the key it proved is the
// session's (CVE-2024-45337). The ssh package keeps the key proven; were
// a handler to keep the one asked about, the admin's could be had by
// asking.
func TestAuthKeepsNothing(t *testing.T) {
	admin := newClientKey(t)
	srv := &ssh.Server{}
	if err := Authenticate(srv); err != nil {
		t.Fatal(err)
	}
	ctx := &recordingContext{perms: &ssh.Permissions{Permissions: &gossh.Permissions{}}}
	if !srv.PublicKeyHandler(ctx, admin.signer.PublicKey()) {
		t.Error("a key refused")
	}
	if !srv.KeyboardInteractiveHandler(ctx, nil) {
		t.Error("keyboard-interactive refused")
	}
	if len(ctx.set) > 0 || len(ctx.perms.Extensions) > 0 || len(ctx.perms.CriticalOptions) > 0 {
		t.Errorf("the handlers kept %v, %+v", ctx.set, ctx.perms)
	}
}

// anonymous authenticates as a client without a key.
var anonymous = gossh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) {
	return nil, nil
})

// clientKey is a client's key pair.
type clientKey struct {
	signer gossh.Signer
	// line is the public key as a line of an authorized_keys file.
	line string
}

// newClientKey makes a fresh client key.
func newClientKey(t *testing.T) clientKey {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	return clientKey{
		signer: signer,
		line:   strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey()))),
	}
}

// auth authenticates with the key.
func (k clientKey) auth() gossh.AuthMethod { return gossh.PublicKeys(k.signer) }
