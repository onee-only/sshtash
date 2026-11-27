// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"io"
	"net"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// catalog is a fixed metadata.Store; it lists in its own order, whatever the
// options.
type catalog []metadata.Repo

func (c catalog) List(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
	return slices.Clone(c), nil
}

func (c catalog) Get(_ context.Context, name string) (metadata.Repo, error) {
	for _, r := range c {
		if r.Name == name {
			return r, nil
		}
	}
	return metadata.Repo{}, metadata.ErrNotFound
}

func (catalog) Put(context.Context, metadata.Repo) error { return nil }
func (catalog) Delete(context.Context, string) error     { return nil }

// fixture is a running server over three repositories, each catalogued under
// a name that is not its path: "team/linear", "tagged" and "empty".
type fixture struct {
	srv  *Server
	addr string
	// heads maps a repository's name to its HEAD commit.
	heads map[string]string
}

func start(t *testing.T) *fixture {
	t.Helper()
	fs := memfs.New()
	heads := map[string]string{}
	for name, build := range map[string]func(billy.Filesystem, string) *git_util.Builder{
		"team/linear": git_util.LinearHistory,
		"tagged":      git_util.Tagged,
	} {
		b := build(fs, "repos/"+name)
		if err := b.Err(); err != nil {
			t.Fatalf("fixture %s: %v", name, err)
		}
		heads[name] = b.Head().String()
	}
	if err := git_util.InitEmptyRepo(fs, "repos/empty"); err != nil {
		t.Fatalf("fixture empty: %v", err)
	}

	var repos catalog
	for _, name := range []string{"team/linear", "tagged", "empty"} {
		repos = append(repos, metadata.Repo{Name: name, Path: "repos/" + name, Description: "the " + name + " fixture"})
	}

	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	srv, err := New(Options{
		HostKeyPath: filepath.Join(t.TempDir(), "host_ed25519"),
		CloneAddr:   l.Addr().String(),
		Repos:       metadata.NewService(repos),
		Open: func(repo metadata.Repo) (*git.Repository, error) {
			return git.Open(fs, repo.Path)
		},
	})
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return &fixture{srv: srv, addr: l.Addr().String(), heads: heads}
}

// session opens an SSH session as an anonymous client, on a connection of
// its own.
func (f *fixture) session(t *testing.T) (*gossh.Session, *gossh.Client) {
	t.Helper()
	client, err := gossh.Dial("tcp", f.addr, &gossh.ClientConfig{
		User:            "test",
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
		Timeout:         5 * time.Second,
	})
	if err != nil {
		t.Fatalf("dial: %v", err)
	}
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close(); _ = client.Close() })
	return sess, client
}

// terminal is the client side of a TUI session: what the server drew, and
// keys to send it.
type terminal struct {
	keys io.Writer

	mu     sync.Mutex
	out    []byte
	seen   int           // how much of out earlier waits have matched
	update chan struct{} // signalled whenever out grows or ends
	ended  bool
}

// openTUI starts the TUI in a 120x40 terminal.
func (f *fixture) openTUI(t *testing.T) (*gossh.Session, *gossh.Client, *terminal) {
	t.Helper()
	sess, client := f.session(t)
	if err := sess.RequestPty("xterm-256color", 40, 120, gossh.TerminalModes{}); err != nil {
		t.Fatalf("pty: %v", err)
	}
	keys, err := sess.StdinPipe()
	if err != nil {
		t.Fatal(err)
	}
	out, err := sess.StdoutPipe()
	if err != nil {
		t.Fatal(err)
	}
	term := &terminal{keys: keys, update: make(chan struct{}, 1)}
	go term.read(out)
	if err := sess.Shell(); err != nil {
		t.Fatalf("shell: %v", err)
	}
	return sess, client, term
}

func (term *terminal) read(r io.Reader) {
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		term.mu.Lock()
		term.out = append(term.out, buf[:n]...)
		term.ended = err != nil
		term.mu.Unlock()
		select {
		case term.update <- struct{}{}:
		default:
		}
		if err != nil {
			return
		}
	}
}

func (term *terminal) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := io.WriteString(term.keys, keys); err != nil {
		t.Fatalf("sending %q: %v", keys, err)
	}
}

// waitFor waits until the server has drawn every one of texts since the last
// wait matched. Text is compared without escapes and spaces: the renderer
// moves the cursor over runs of blanks rather than drawing them.
func (term *terminal) waitFor(t *testing.T, texts ...string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		term.mu.Lock()
		got := strings.Join(strings.Fields(ansi.Strip(string(term.out[term.seen:]))), "")
		found := true
		for _, text := range texts {
			found = found && strings.Contains(got, strings.Join(strings.Fields(text), ""))
		}
		ended := term.ended
		if found {
			term.seen = len(term.out)
		}
		term.mu.Unlock()
		if found {
			return
		}
		if ended {
			t.Fatalf("session ended before %q was drawn", texts)
		}
		select {
		case <-term.update:
		case <-deadline:
			t.Fatalf("%q not drawn within 5s; drew %q", texts, got)
		}
	}
}

// raw is everything the server sent.
func (term *terminal) raw() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return string(term.out)
}

// waitEnd waits for sess to end and returns its error.
func waitEnd(t *testing.T, sess *gossh.Session) error {
	t.Helper()
	done := make(chan error, 1)
	go func() { done <- sess.Wait() }()
	select {
	case err := <-done:
		return err
	case <-time.After(5 * time.Second):
		t.Fatal("session did not end within 5s")
		return nil
	}
}

// TestTUI walks the TUI over SSH: the hello screen, the index, a repository
// and its clone address, a resize, and back out, which ends the session.
func TestTUI(t *testing.T) {
	f := start(t)
	sess, _, term := f.openTUI(t)

	term.waitFor(t, "TTY diagnostics", "xterm-256color", "120×40")

	term.press(t, "\r")
	term.waitFor(t, "Repositories", "the team/linear fixture", "the tagged fixture")

	// The catalog lists in its own order, so team/linear is selected.
	term.press(t, "\r")
	term.waitFor(t, "print greeting")

	// c copies the clone address to the client's clipboard (OSC 52).
	term.press(t, "c")
	addr := "ssh://" + f.addr + "/team/linear.git"
	osc52 := ansi.SetSystemClipboard(addr)
	deadline := time.Now().Add(5 * time.Second)
	for !strings.Contains(term.raw(), osc52) {
		if time.Now().After(deadline) {
			t.Fatalf("clipboard not set to %q (%q)", addr, base64.StdEncoding.EncodeToString([]byte(addr)))
		}
		time.Sleep(10 * time.Millisecond)
	}

	if err := sess.WindowChange(20, 60); err != nil {
		t.Fatalf("resize: %v", err)
	}
	term.waitFor(t, "Terminal too small", "have 60×20")
	if err := sess.WindowChange(40, 120); err != nil {
		t.Fatalf("resize: %v", err)
	}
	term.waitFor(t, "print greeting")

	// Back to the index, to the hello screen, and out.
	term.press(t, "q")
	term.waitFor(t, "Repositories")
	term.press(t, "q")
	term.waitFor(t, "TTY diagnostics")
	term.press(t, "q")
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	if !strings.Contains(term.raw(), ansi.ResetModeAltScreenSaveCursor) {
		t.Error("the terminal was left in the alternate screen")
	}
}

// TestShutdownEndsTUI checks that Shutdown ends TUI sessions at once rather
// than waiting out its context, and gives their terminals back. Shutdown
// returns once the client, its session over, hangs up.
func TestShutdownEndsTUI(t *testing.T) {
	f := start(t)
	sess, client, term := f.openTUI(t)
	term.waitFor(t, "TTY diagnostics")

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown := make(chan error, 1)
	go func() { shutdown <- f.srv.Shutdown(ctx) }()

	begun := time.Now()
	_ = waitEnd(t, sess)
	if d := time.Since(begun); d > 2*time.Second {
		t.Errorf("the session took %v to end", d)
	}
	if !strings.Contains(term.raw(), ansi.ResetModeAltScreenSaveCursor) {
		t.Error("the terminal was left in the alternate screen")
	}
	_ = client.Close()
	if err := <-shutdown; err != nil {
		t.Errorf("Shutdown: %v", err)
	}
}

// TestShutdownTimesOut checks that a connection still open when Shutdown's
// context is done is closed, and the context's error returned.
func TestShutdownTimesOut(t *testing.T) {
	f := start(t)
	_, client, term := f.openTUI(t)
	term.waitFor(t, "TTY diagnostics")

	ctx, cancel := context.WithTimeout(context.Background(), 100*time.Millisecond)
	defer cancel()
	if err := f.srv.Shutdown(ctx); !errors.Is(err, context.DeadlineExceeded) {
		t.Errorf("Shutdown = %v, want context.DeadlineExceeded", err)
	}
	closed := make(chan struct{})
	go func() { _ = client.Wait(); close(closed) }()
	select {
	case <-closed:
	case <-time.After(5 * time.Second):
		t.Error("the connection was not closed")
	}
}

// run runs cmd in a session without a terminal, with stdin as its input.
func (f *fixture) run(t *testing.T, cmd, stdin string) (stdout, stderr string, status int) {
	t.Helper()
	sess, _ := f.session(t)
	var out, errOut bytes.Buffer
	sess.Stdin = strings.NewReader(stdin)
	sess.Stdout, sess.Stderr = &out, &errOut
	err := sess.Run(cmd)
	var exit *gossh.ExitError
	switch {
	case err == nil:
	case errors.As(err, &exit):
		status = exit.ExitStatus()
	default:
		t.Fatalf("running %q: %v", cmd, err)
	}
	return out.String(), errOut.String(), status
}

func TestUploadPackNames(t *testing.T) {
	f := start(t)
	ref := f.heads["team/linear"] + " HEAD"
	for _, name := range []string{"/team/linear.git", "team/linear.git", "/team/linear", "/team/./x/../linear.git", "'/team/linear.git'"} {
		// A flush right away is a client that wants nothing.
		out, errOut, status := f.run(t, "git-upload-pack "+name, "0000")
		if status != 0 || !strings.Contains(out, ref) {
			t.Errorf("%s: status %d, stderr %q, stdout %q; want the advertisement of team/linear", name, status, errOut, out)
		}
	}
}

func TestUploadPackRefused(t *testing.T) {
	f := start(t)
	for _, tc := range []struct{ cmd, stderr string }{
		{"git-upload-pack /nope.git", "sshtash: repository not found"},
		// A repository is reached by its name, never its path.
		{"git-upload-pack /repos/team/linear.git", "sshtash: repository not found"},
		{"git-upload-pack /../repos/team/linear.git", "sshtash: repository not found"},
		{"git-upload-pack", "sshtash: usage: git-upload-pack <repository>"},
		{"git-receive-pack /team/linear.git", "sshtash: repositories are read-only"},
		{"git-upload-archive /team/linear.git", "sshtash: git-upload-archive is not supported"},
		// Anything else without a terminal never reaches the TUI.
		{"ls", "Requires an active PTY"},
	} {
		out, errOut, status := f.run(t, tc.cmd, "")
		got := strings.TrimSpace(errOut + out)
		if status != 1 || got != tc.stderr {
			t.Errorf("%s: status %d, output %q; want 1, %q", tc.cmd, status, got, tc.stderr)
		}
	}
}
