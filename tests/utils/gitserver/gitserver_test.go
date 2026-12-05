// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package gitserver_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"testing"
	"time"

	gossh "golang.org/x/crypto/ssh"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/gitserver"
)

// TestSSHEnds checks the test a server serves over ssh ends, a client
// still connected, with a command still running: the server stops
// serving it.
func TestSSHEnds(t *testing.T) {
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	var client *gossh.Client
	start := time.Now()
	t.Run("serve", func(t *testing.T) {
		s := gitserver.New(t, git_util.LinearHistory)
		addr := s.SSH(t, signer.PublicKey())
		client, err = gossh.Dial("tcp", addr, &gossh.ClientConfig{
			User: "git", Auth: []gossh.AuthMethod{gossh.PublicKeys(signer)},
			HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
		})
		if err != nil {
			t.Fatal(err)
		}
		sess, err := client.NewSession()
		if err != nil {
			t.Fatal(err)
		}
		// Advertises, then waits for what the client wants: it never says.
		if err := sess.Start("git-upload-pack '" + gitserver.Path + "'"); err != nil {
			t.Fatal(err)
		}
	})
	defer func() { _ = client.Close() }()
	if d := time.Since(start); d > 5*time.Second {
		t.Errorf("the server took %v to stop", d)
	}
	closed := make(chan struct{})
	go func() { _ = client.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the client's connection was left open")
	}
}
