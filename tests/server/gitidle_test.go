// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"bytes"
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/server"
)

// TestGitIdle checks a fetch that stalls is ended, and the client told why.
func TestGitIdle(t *testing.T) {
	f := startWith(t, func(o *server.Options) { o.GitIdleTimeout = 300 * time.Millisecond })
	sess, _ := f.session(t)
	var out, errOut bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errOut
	stdin, err := sess.StdinPipe() // never written: a client stalled
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	err = sess.Run("git-upload-pack /tagged.git")
	if err == nil || !strings.Contains(errOut.String(), "sshtash: closed after 300ms without data") {
		t.Errorf("Run = %v, stderr %q", err, errOut.String())
	}
	if !strings.Contains(out.String(), f.heads["tagged"]) {
		t.Errorf("the refs were not advertised first: %q", out.String())
	}
}
