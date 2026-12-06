// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"bytes"
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/server"
)

// TestRaw checks an address with --raw, without a terminal, is written as
// it is: a file, a directory, at a revision or HEAD's, the repository named
// in any case; and what is not there is an error saying what, as is what
// the viewer may not see.
func TestRaw(t *testing.T) {
	f := start(t)
	head := git.ShortHash(f.heads["tagged"])
	for _, tc := range []struct {
		cmd, out, stderr string
		status           int
	}{
		{"tagged --path=version.txt --raw", "0.2.0\n", "", 0},
		{"tagged@v0.1.0 --path version.txt --raw", "0.1.0\n", "", 0},
		{"/tagged.git@refs/tags/v0.1.0 --raw --path=/version.txt", "0.1.0\n", "", 0},
		{"tagged@" + head + " --raw", "version.txt\n", "", 0},
		{"tagged --raw", "version.txt\n", "", 0},
		{"tagged@nope --raw", "", "sshtash: nope: no such revision", 1},
		{"tagged --path=gone.txt --raw", "", "sshtash: gone.txt: no such path at " + head, 1},
		{"tagged:3 --raw", "", "sshtash: tagged:3: nothing has that number", 1},
		{"empty --raw", "", "sshtash: empty has no commits", 1},
		{"nope --raw", "", "sshtash: repository not found", 1},
		// To anyone but the admin, a private repository does not exist.
		{"hidden --raw", "", "sshtash: repository not found", 1},
	} {
		out, errOut, status := f.run(t, tc.cmd, "")
		if out != tc.out || strings.TrimSpace(errOut) != tc.stderr || status != tc.status {
			t.Errorf("%s: status %d, stdout %q, stderr %q; want %d, %q, %q", tc.cmd, status, out, errOut, tc.status, tc.out, tc.stderr)
		}
	}
	if out, errOut, status := f.runAs(t, f.admin.auth(), "hidden --raw", ""); status != 0 || out != "README.md\nmain.go\n" {
		t.Errorf("the admin's hidden --raw: status %d, stdout %q, stderr %q", status, out, errOut)
	}
}

// TestRawBusy checks that with every slot of the fetches' taken, a file
// asked for is waited for under the watch, and the client told the server
// is busy, but the admin's is written, on the slot kept for the admin.
func TestRawBusy(t *testing.T) {
	var pool *git.Pool
	f := startWith(t, func(o *server.Options) {
		o.GitIdleTimeout = 50 * time.Millisecond
		pool = git.NewPool(o.Pool.FS(), git.Limits{Fetches: 2})
		o.Pool = pool
	})
	// Every slot, as many as are free: one is taken at once while there is.
	for {
		ctx, cancel := context.WithTimeout(t.Context(), 100*time.Millisecond)
		release, err := pool.Fetches().Acquire(ctx)
		cancel()
		if err != nil {
			break
		}
		defer release()
	}
	// Without the watch, this waits for good: the test times out.
	if out, errOut, status := f.run(t, "tagged --path=version.txt --raw", ""); status != 1 || out != "" || strings.TrimSpace(errOut) != "sshtash: the server is busy; try again later" {
		t.Errorf("status %d, stdout %q, stderr %q; want 1 and told the server is busy", status, out, errOut)
	}
	if out, errOut, status := f.runAs(t, f.admin.auth(), "tagged --path=version.txt --raw", ""); status != 0 || out != "0.2.0\n" {
		t.Errorf("the admin's: status %d, stdout %q, stderr %q", status, out, errOut)
	}
}

// TestAddressRefused checks a command that is no address is refused with
// the usage, and one without a terminal or --raw told how to have it, and
// --raw in a terminal refused.
func TestAddressRefused(t *testing.T) {
	f := start(t)
	for _, cmd := range []string{"tagged --force", "tagged:0", "a b", "tagged:3 --path=x"} {
		_, errOut, status := f.run(t, cmd, "")
		if status != 2 || !strings.HasPrefix(errOut, "sshtash: usage: ") {
			t.Errorf("%s: status %d, stderr %q; want 2 and the usage", cmd, status, errOut)
		}
	}

	_, errOut, status := f.run(t, "tagged@v0.1.0 --path=version.txt", "")
	port := f.addr[strings.LastIndexByte(f.addr, ':')+1:]
	for _, want := range []string{
		"needs a terminal",
		"ssh -t -p " + port + " 127.0.0.1 tagged@v0.1.0 --path=version.txt\n",
		"ssh -p " + port + " 127.0.0.1 tagged@v0.1.0 --path=version.txt --raw\n",
	} {
		if status != 1 || !strings.Contains(errOut, want) {
			t.Errorf("without a terminal: status %d, stderr %q; want 1, with %q", status, errOut, want)
		}
	}

	sess, _ := f.session(t)
	if err := sess.RequestPty("xterm-256color", 40, 120, gossh.TerminalModes{}); err != nil {
		t.Fatal(err)
	}
	var out, stderr bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &stderr
	var exit *gossh.ExitError
	if err := sess.Run("tagged --raw"); !errors.As(err, &exit) || exit.ExitStatus() != 2 || !strings.Contains(stderr.String(), "--raw is written as it is") {
		t.Errorf("--raw in a terminal: %v, stdout %q, stderr %q", err, out.String(), stderr.String())
	}
}

// TestAddressOpensTUI checks an address in a terminal opens the TUI at what
// it names, past the hello screen; a revision not there opens HEAD's, saying
// so; and y and Y copy the commands that have what is shown, shown and raw.
func TestAddressOpensTUI(t *testing.T) {
	f := start(t)
	sess, _ := f.session(t)
	term := startCommand(t, sess, "tagged --path=version.txt")
	term.waitFor(t, shows("version.txt", "0.2.0"), "Your TTY:")

	port := f.addr[strings.LastIndexByte(f.addr, ':')+1:]
	for key, cmd := range map[string]string{
		"y": "ssh -t -p " + port + " 127.0.0.1 tagged@" + f.heads["tagged"] + " --path=version.txt",
		"Y": "ssh -p " + port + " 127.0.0.1 tagged@" + f.heads["tagged"] + " --path=version.txt --raw",
	} {
		term.press(t, key)
		osc52 := ansi.SetSystemClipboard(cmd)
		deadline := time.Now().Add(5 * time.Second)
		for !strings.Contains(term.raw(), osc52) {
			if time.Now().After(deadline) {
				t.Fatalf("%s: clipboard not set to %q", key, cmd)
			}
			time.Sleep(10 * time.Millisecond)
		}
	}

	sess, _ = f.session(t)
	term = startCommand(t, sess, "tagged@nope")
	term.waitFor(t, shows("nope: no such revision, showing", "version.txt"))

	// One not there opens the index, saying so.
	sess, _ = f.session(t)
	term = startCommand(t, sess, "hidden")
	term.waitFor(t, shows(`There is no repository "hidden".`, "the tagged fixture"))
}
