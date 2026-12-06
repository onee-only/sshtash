// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"

	"charm.land/log/v2"
	gossh "golang.org/x/crypto/ssh"
)

// clientKey is a client's key pair.
type clientKey struct {
	signer gossh.Signer
	// line is the public key as a line of an authorized_keys file.
	line string
	// path is the private key's file, for ssh -i.
	path string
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
	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	line := strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey())))
	return clientKey{signer: signer, line: line, path: path}
}

// auth authenticates with the key.
func (k clientKey) auth() gossh.AuthMethod { return gossh.PublicKeys(k.signer) }

// TestSessionLogged checks a session is logged with what its client chose,
// escaped: a user name cannot pass for a log line of its own. (The logger
// sets a value of more than one line apart, each marked as its own.)
func TestSessionLogged(t *testing.T) {
	var out syncBuffer
	log.SetOutput(&out)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	f := start(t)
	cfg := &gossh.ClientConfig{
		User:            "x\nINFO session admin=true",
		Auth:            []gossh.AuthMethod{anonymous},
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server
	}
	c, err := gossh.Dial("tcp", f.addr, cfg)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	s, err := c.NewSession()
	if err != nil {
		t.Fatal(err)
	}
	_ = s.Run("git-upload-pack /nope.git")
	logged := out.String()
	if !strings.Contains(logged, "user=") || !strings.Contains(logged, `command="git-upload-pack /nope.git"`) {
		t.Errorf("logged:\n%s", logged)
	}
	for _, l := range strings.Split(logged, "\n") {
		if strings.HasPrefix(strings.TrimSpace(l), "INFO session admin=true") {
			t.Errorf("a line was forged: %q", l)
		}
	}
}

// syncBuffer is a bytes.Buffer safe to write from the server's goroutines.
type syncBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *syncBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *syncBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}
