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
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"
	"github.com/charmbracelet/x/vt"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/access"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// catalog is a fixed metadata.Store; it lists in its own order, whatever the
// options.
type catalog []metadata.Repo

func (c catalog) List(_ context.Context, opts metadata.ListOptions) ([]metadata.Repo, error) {
	var kept []metadata.Repo
	for _, r := range c {
		if opts.Keeps(r) {
			kept = append(kept, r)
		}
	}
	return kept, nil
}

func (c catalog) Get(_ context.Context, name string) (metadata.Repo, error) {
	for _, r := range c {
		if r.Name == name {
			return r, nil
		}
	}
	return metadata.Repo{}, metadata.ErrNotFound
}

func (c catalog) GetByPath(_ context.Context, path string) (metadata.Repo, error) {
	for _, r := range c {
		if r.Path == path {
			return r, nil
		}
	}
	return metadata.Repo{}, metadata.ErrNotFound
}

func (catalog) Create(context.Context, metadata.Repo) error { return nil }
func (catalog) Modify(_ context.Context, _ string, change func(metadata.Repo) (metadata.Repo, error)) (metadata.Repo, error) {
	return change(metadata.Repo{})
}
func (catalog) Delete(context.Context, string, string) error { return nil }

// fixture is a running server over four repositories, each catalogued under
// a name that is not its path: "team/linear", "tagged" and "empty", and
// "hidden", which is private. Its admin has the key admin.
type fixture struct {
	srv  *Server
	addr string
	// heads maps a repository's name to its HEAD commit.
	heads map[string]string
	// admin is the admin's key, for a fixture made by start.
	admin clientKey
}

func start(t *testing.T) *fixture {
	t.Helper()
	return startWith(t, func(*Options) {})
}

// startWith is start with the options as set changes them.
func startWith(t *testing.T, set func(*Options)) *fixture {
	t.Helper()
	fs := memfs.New()
	heads := map[string]string{}
	for name, build := range map[string]func(billy.Filesystem, string) *git_util.Builder{
		"team/linear": git_util.LinearHistory,
		"tagged":      git_util.Tagged,
		"hidden":      git_util.LinearHistory,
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

	var listed catalog
	for _, name := range []string{"team/linear", "tagged", "empty", "hidden"} {
		listed = append(listed, metadata.Repo{Name: name, Path: "repos/" + name, Description: "the " + name + " fixture", Private: name == "hidden"})
	}

	admin := newClientKey(t)
	policy, err := access.New([]string{admin.line}, nil)
	if err != nil {
		t.Fatal(err)
	}
	svc, pool := metadata.NewService(listed), git.NewPool(fs, 0)
	opts := Options{
		Access: policy,
		Repos:  svc,
		Pool:   pool,
		// The catalog changes nothing, but sessions offered to change it
		// show so.
		Manage: repos.New(svc, pool),
	}
	set(&opts)
	f := serve(t, opts)
	f.heads, f.admin = heads, admin
	return f
}

// serve runs a server with opts, on a fresh host key and a port of its own,
// which clone addresses name.
func serve(t *testing.T, opts Options) *fixture {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}
	opts.HostKeyPath = filepath.Join(t.TempDir(), "host_ed25519")
	opts.CloneAddr = l.Addr().String()
	srv, err := New(opts)
	if err != nil {
		t.Fatalf("New: %v", err)
	}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	f := &fixture{srv: srv, addr: l.Addr().String()}
	// Serving, once a client gets in: a Shutdown or Close before Serve has
	// begun races with it in the ssh package.
	for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		c, err := f.dial()
		if err == nil {
			_ = c.Close()
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the server does not serve: %v", err)
		}
	}
	return f
}

// anonymous is how a client without a key authenticates: by
// keyboard-interactive authentication, which asks nothing.
var anonymous = gossh.KeyboardInteractive(func(string, string, []string, []bool) ([]string, error) {
	return nil, nil
})

// dial connects to the server authenticating with auth, anonymously when
// none is given; or fails.
func (f *fixture) dial(auth ...gossh.AuthMethod) (*gossh.Client, error) {
	if len(auth) == 0 {
		auth = []gossh.AuthMethod{anonymous}
	}
	return gossh.Dial("tcp", f.addr, &gossh.ClientConfig{
		User:            "test",
		Auth:            auth,
		HostKeyCallback: gossh.InsecureIgnoreHostKey(), //nolint:gosec // a test server's fresh key
		Timeout:         5 * time.Second,
	})
}

// session opens an SSH session on a connection of its own, authenticating
// with auth (see dial).
func (f *fixture) session(t *testing.T, auth ...gossh.AuthMethod) (*gossh.Session, *gossh.Client) {
	t.Helper()
	client, err := f.dial(auth...)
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

// terminal is the client side of a TUI session: a terminal emulator that
// draws what the server sends and answers its queries, as the user's
// terminal would, and keys to send it.
type terminal struct {
	vt   *vt.SafeEmulator
	keys *lockedWriter // the session's stdin: keys and the emulator's answers

	mu     sync.Mutex
	sent   []byte        // everything the server sent
	update chan struct{} // signalled whenever the server sends more, or ends
	ended  bool
	done   chan struct{} // closed once the server's output has ended
}

// lockedWriter serialises the writes of the keys and of the emulator's
// answers.
type lockedWriter struct {
	mu sync.Mutex
	w  io.Writer
}

func (l *lockedWriter) Write(p []byte) (int, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.w.Write(p)
}

// openTUI starts the TUI in a 120x40 terminal, authenticating with auth
// (see dial).
func (f *fixture) openTUI(t *testing.T, auth ...gossh.AuthMethod) (*gossh.Session, *gossh.Client, *terminal) {
	t.Helper()
	sess, client := f.session(t, auth...)
	return sess, client, startTUI(t, sess)
}

// openTUIOn starts the TUI in a session of its own on client.
func openTUIOn(t *testing.T, client *gossh.Client) (*gossh.Session, *terminal) {
	t.Helper()
	sess, err := client.NewSession()
	if err != nil {
		t.Fatalf("session: %v", err)
	}
	t.Cleanup(func() { _ = sess.Close() })
	return sess, startTUI(t, sess)
}

// startTUI starts the TUI in sess, in a 120x40 terminal.
func startTUI(t *testing.T, sess *gossh.Session) *terminal {
	t.Helper()
	return startCommand(t, sess, "")
}

// startCommand runs cmd in sess, in a 120x40 terminal; "" for none, the
// TUI from its start.
func startCommand(t *testing.T, sess *gossh.Session, cmd string) *terminal {
	t.Helper()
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
	term := &terminal{
		vt:     vt.NewSafeEmulator(120, 40),
		keys:   &lockedWriter{w: keys},
		update: make(chan struct{}, 1),
		done:   make(chan struct{}),
	}
	go term.read(out)
	var stop atomic.Bool
	go term.answer(&stop)
	t.Cleanup(func() {
		_ = sess.Close()
		<-term.done
		// The emulator cannot be closed while it is read from (its Close
		// races with Read), so answer is woken to see it should stop.
		stop.Store(true)
		_, _ = term.vt.InputPipe().Write([]byte{0})
	})
	start := sess.Shell
	if cmd != "" {
		start = func() error { return sess.Start(cmd) }
	}
	if err := start(); err != nil {
		t.Fatalf("starting %q: %v", cmd, err)
	}
	return term
}

// read feeds what the server sends to the emulator.
func (term *terminal) read(r io.Reader) {
	defer close(term.done)
	buf := make([]byte, 32<<10)
	for {
		n, err := r.Read(buf)
		_, _ = term.vt.Write(buf[:n])
		term.mu.Lock()
		term.sent = append(term.sent, buf[:n]...)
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

// answer sends the emulator's answers to the server's queries, until stop is
// set and the emulator has something more to read.
func (term *terminal) answer(stop *atomic.Bool) {
	buf := make([]byte, 4<<10)
	for {
		n, err := term.vt.Read(buf)
		if err != nil || stop.Load() {
			return
		}
		_, _ = term.keys.Write(buf[:n]) // fails once the session is over
	}
}

func (term *terminal) press(t *testing.T, keys string) {
	t.Helper()
	if _, err := io.WriteString(term.keys, keys); err != nil {
		t.Fatalf("sending %q: %v", keys, err)
	}
}

// resize resizes the terminal, as a user resizing their window does.
func (term *terminal) resize(t *testing.T, sess *gossh.Session, width, height int) {
	t.Helper()
	term.vt.Resize(width, height)
	if err := sess.WindowChange(height, width); err != nil {
		t.Fatalf("resize: %v", err)
	}
}

// screen is the text on the terminal's screen, a line per row.
func (term *terminal) screen() string {
	return ansi.Strip(term.vt.Render())
}

// waitFor waits until the screen shows every one of texts, and none of
// gone (when given): what the screen shows at once, not what was drawn at
// some point.
func (term *terminal) waitFor(t *testing.T, texts []string, gone ...string) {
	t.Helper()
	deadline := time.After(5 * time.Second)
	for {
		screen := term.screen()
		ok := true
		for _, text := range texts {
			ok = ok && strings.Contains(screen, text)
		}
		for _, text := range gone {
			ok = ok && !strings.Contains(screen, text)
		}
		if ok {
			return
		}
		term.mu.Lock()
		ended := term.ended
		term.mu.Unlock()
		if ended {
			t.Fatalf("session ended before the screen showed %q without %q:\n%s", texts, gone, screen)
		}
		select {
		case <-term.update:
		case <-deadline:
			t.Fatalf("the screen did not show %q without %q within 5s:\n%s", texts, gone, screen)
		}
	}
}

// shows is the texts waitFor waits for.
func shows(texts ...string) []string { return texts }

// raw is everything the server sent.
func (term *terminal) raw() string {
	term.mu.Lock()
	defer term.mu.Unlock()
	return string(term.sent)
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

	// The emulator answers the screen's queries, as a terminal would.
	term.waitFor(t, shows("Your TTY:", "xterm-256color", "120×40", "Background      dark"), "(querying…)")

	term.press(t, "\r")
	term.waitFor(t, shows("Repositories", "the team/linear fixture", "the tagged fixture"), "Your TTY:")

	// The catalog lists in its own order, so team/linear is selected.
	term.press(t, "\r")
	term.waitFor(t, shows("print greeting"), "the tagged fixture")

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

	term.resize(t, sess, 60, 20)
	term.waitFor(t, shows("Terminal too small", "have 60×20"), "print greeting")
	term.resize(t, sess, 120, 40)
	term.waitFor(t, shows("print greeting"), "Terminal too small")

	// Back to the index, to the hello screen, and out.
	term.press(t, "q")
	term.waitFor(t, shows("Repositories"), "print greeting")
	term.press(t, "q")
	term.waitFor(t, shows("Your TTY:"), "Repositories")
	term.press(t, "q")
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	<-term.done
	if term.vt.IsAltScreen() {
		t.Error("the terminal was left in the alternate screen")
	}
}

// TestTUIManageOff checks the admin's session on a server without a
// Manager offers to change nothing.
func TestTUIManageOff(t *testing.T) {
	f := startWith(t, func(o *Options) { o.Manage = nil })
	_, _, term := f.openTUI(t, f.admin.auth())
	term.waitFor(t, shows("Your TTY:"), "(querying…)")
	term.press(t, "\r")
	term.waitFor(t, shows("Repositories", "the team/linear fixture"))
	if screen := term.screen(); strings.Contains(screen, "n new") {
		t.Errorf("the index offers a new repository:\n%s", screen)
	}
}

// TestTUICreates checks the admin's session changes the catalog: a
// repository created on the index is catalogued, stored and opened.
func TestTUICreates(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc, fs := metadata.NewService(store), memfs.New()
	pool := git.NewPool(fs, 0)
	// The test's clients connect from 127.0.0.1: the admin's address.
	policy, err := access.New(nil, []string{"127.0.0.1"})
	if err != nil {
		t.Fatal(err)
	}
	f := serve(t, Options{
		Access: policy,
		Repos:  svc,
		Pool:   pool,
		Manage: repos.New(svc, pool),
	})
	_, _, term := f.openTUI(t)
	term.waitFor(t, shows("Your TTY:"), "(querying…)")
	term.press(t, "\r")
	term.waitFor(t, shows("Repositories", "n new"))
	term.press(t, "n")
	term.waitFor(t, shows("New repository"))
	term.press(t, "made\r")
	term.waitFor(t, shows("made", "This repository is not initialized.", "Manage"), "New repository")
	repo, err := svc.Get(t.Context(), "made")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if _, err := git.Open(fs, repo.Path); err != nil {
		t.Errorf("Open: %v", err)
	}
}

// TestTUIAccess checks only the admin sees the private repositories and
// may change the catalog.
func TestTUIAccess(t *testing.T) {
	f := start(t)
	for _, c := range []struct {
		who  string
		auth []gossh.AuthMethod
	}{
		{"anonymous", []gossh.AuthMethod{anonymous}},
		{"another key", []gossh.AuthMethod{newClientKey(t).auth()}},
		{"admin", []gossh.AuthMethod{f.admin.auth()}},
	} {
		_, _, term := f.openTUI(t, c.auth...)
		term.waitFor(t, shows("Your TTY:"), "(querying…)")
		term.press(t, "\r")
		term.waitFor(t, shows("Repositories", "the team/linear fixture"))
		screen := term.screen()
		admin := c.who == "admin"
		if got := strings.Contains(screen, "the hidden fixture"); got != admin {
			t.Errorf("%s: the private repository listed %v:\n%s", c.who, got, screen)
		}
		if got := strings.Contains(screen, "n new"); got != admin {
			t.Errorf("%s: creating offered %v:\n%s", c.who, got, screen)
		}
	}
}

// TestShutdownEndsTUI checks that Shutdown ends TUI sessions at once rather
// than waiting out its context, and gives their terminals back. Shutdown
// returns once the client, its session over, hangs up.
func TestShutdownEndsTUI(t *testing.T) {
	f := start(t)
	sess, client, term := f.openTUI(t)
	term.waitFor(t, shows("Your TTY:"))

	ctx, cancel := context.WithTimeout(context.Background(), 5*time.Second)
	defer cancel()
	shutdown := make(chan error, 1)
	go func() { shutdown <- f.srv.Shutdown(ctx) }()

	begun := time.Now()
	_ = waitEnd(t, sess)
	if d := time.Since(begun); d > 2*time.Second {
		t.Errorf("the session took %v to end", d)
	}
	<-term.done
	if term.vt.IsAltScreen() {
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
	term.waitFor(t, shows("Your TTY:"))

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
			f := start(t)
			end, _ := f.srv.git.running.Start() // as a command still recording its push
			stopped := make(chan struct{})
			go func() { _ = stop(f.srv); close(stopped) }()
			// Stopping, once no command may start: it waits then.
			for deadline := time.Now().Add(5 * time.Second); ; time.Sleep(time.Millisecond) {
				started, ok := f.srv.git.running.Start()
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

// run runs cmd in a session without a terminal, with stdin as its input, as
// an anonymous client.
func (f *fixture) run(t *testing.T, cmd, stdin string) (stdout, stderr string, status int) {
	t.Helper()
	return f.runAs(t, anonymous, cmd, stdin)
}

// runAs is run authenticating with auth.
func (f *fixture) runAs(t *testing.T, auth gossh.AuthMethod, cmd, stdin string) (stdout, stderr string, status int) {
	t.Helper()
	sess, _ := f.session(t, auth)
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
	for _, name := range []string{"/team/linear.git", "team/linear.git", "/team/linear", "/team/./x/../linear.git", "'/team/linear.git'", "/team/linear.GIT"} {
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
		// To anyone but the admin, a private repository does not exist.
		{"git-upload-pack /hidden.git", "sshtash: repository not found"},
		// A repository is reached by its name, never its path.
		{"git-upload-pack /repos/team/linear.git", "sshtash: repository not found"},
		{"git-upload-pack /../repos/team/linear.git", "sshtash: repository not found"},
		{"git-upload-pack", "sshtash: usage: git-upload-pack <repository>"},
		{"git-receive-pack /team/linear.git", "sshtash: only the admin may push"},
		{"git-receive-pack /hidden.git", "sshtash: repository not found"},
		{"git-receive-pack /nope.git", "sshtash: repository not found"},
		{"git-receive-pack", "sshtash: usage: git-receive-pack <repository>"},
		{"git-upload-archive /team/linear.git", "sshtash: git-upload-archive is not supported"},
	} {
		out, errOut, status := f.run(t, tc.cmd, "")
		got := strings.TrimSpace(errOut + out)
		if status != 1 || got != tc.stderr {
			t.Errorf("%s: status %d, output %q; want 1, %q", tc.cmd, status, got, tc.stderr)
		}
	}
}

// TestReceivePackOff checks a server without a Manager takes no pushes,
// the admin's either.
func TestReceivePackOff(t *testing.T) {
	f := startWith(t, func(o *Options) { o.Manage = nil })
	_, errOut, status := f.runAs(t, f.admin.auth(), "git-receive-pack /team/linear.git", "")
	if status != 1 || strings.TrimSpace(errOut) != "sshtash: this server takes no pushes" {
		t.Errorf("status %d, stderr %q; want the push refused", status, errOut)
	}
}

// TestUploadPackPrivate checks the admin fetches a private repository, and
// a client with another key is told it does not exist.
func TestUploadPackPrivate(t *testing.T) {
	f := start(t)
	ref := f.heads["hidden"] + " HEAD"
	if out, errOut, status := f.runAs(t, f.admin.auth(), "git-upload-pack /hidden.git", "0000"); status != 0 || !strings.Contains(out, ref) {
		t.Errorf("the admin: status %d, stderr %q, stdout %q", status, errOut, out)
	}
	out, errOut, status := f.runAs(t, newClientKey(t).auth(), "git-upload-pack /hidden.git", "0000")
	if got := strings.TrimSpace(errOut + out); status != 1 || got != "sshtash: repository not found" {
		t.Errorf("another key: status %d, output %q", status, got)
	}
}
