// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-billy/v6/osfs"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/require"
)

// gitClient runs the git and ssh binaries against a fixture server, skipping
// the test when either is missing (failing it if require.Env is set). It
// authenticates with a key of its own, as ssh in batch mode cannot without
// one: anonymously, unless the server takes the key for the admin's.
type gitClient struct {
	f   *fixture
	dir string
	env []string
}

func newGitClient(t *testing.T, f *fixture) *gitClient {
	t.Helper()
	return newGitClientWith(t, f, newClientKey(t))
}

// newGitClientWith is a gitClient authenticating with key.
func newGitClientWith(t *testing.T, f *fixture, key clientKey) *gitClient {
	t.Helper()
	require.Binaries(t, "git", "ssh")
	_, port, err := net.SplitHostPort(f.addr)
	if err != nil {
		t.Fatal(err)
	}
	// No user or system configuration, of git or ssh, takes part.
	sshCmd := "ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=no" +
		" -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR" +
		" -o IdentitiesOnly=yes -i " + key.path + " -p " + port
	env := append(require.GitEnv(),
		"GIT_SSH_COMMAND="+sshCmd,
		"GIT_CONFIG_NOSYSTEM=1",
		"GIT_CONFIG_GLOBAL=/dev/null",
		"GIT_TERMINAL_PROMPT=0",
	)
	return &gitClient{f: f, dir: t.TempDir(), env: env}
}

// url is the clone address of the repository called name, as the TUI offers
// it.
func (c *gitClient) url(name string) string {
	return "ssh://" + c.f.addr + "/" + name + ".git"
}

// git runs git in dir (relative to the client's directory) and returns its
// combined output.
func (c *gitClient) git(t *testing.T, dir string, args ...string) (string, error) {
	t.Helper()
	cmd := exec.Command("git", args...)
	cmd.Dir = filepath.Join(c.dir, dir)
	cmd.Env = c.env
	out, err := cmd.CombinedOutput()
	return strings.TrimSpace(string(out)), err
}

func (c *gitClient) mustGit(t *testing.T, dir string, args ...string) string {
	t.Helper()
	out, err := c.git(t, dir, args...)
	if err != nil {
		t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
	}
	return out
}

func TestGitClone(t *testing.T) {
	f := start(t)
	c := newGitClient(t, f)
	head := f.heads["team/linear"]

	for _, version := range []string{"0", "1", "2"} {
		dir := "v" + version
		c.mustGit(t, "", "-c", "protocol.version="+version, "clone", "-q", c.url("team/linear"), dir)
		if got := c.mustGit(t, dir, "rev-parse", "HEAD"); got != head {
			t.Errorf("protocol %s: HEAD = %s, want %s", version, got, head)
		}
		if got := c.mustGit(t, dir, "rev-list", "--count", "HEAD"); got != "4" {
			t.Errorf("protocol %s: %s commits, want 4", version, got)
		}
		c.mustGit(t, dir, "fsck", "--strict")
	}

	// Fetching into a clone that is up to date.
	c.mustGit(t, "v2", "fetch", "-q")

	c.mustGit(t, "", "clone", "-q", "--depth", "1", c.url("team/linear"), "shallow")
	if got := c.mustGit(t, "shallow", "rev-list", "--count", "HEAD"); got != "1" {
		t.Errorf("shallow clone: %s commits, want 1", got)
	}
}

func TestGitCloneTags(t *testing.T) {
	f := start(t)
	c := newGitClient(t, f)
	c.mustGit(t, "", "clone", "-q", c.url("tagged"), "tagged")
	if got := c.mustGit(t, "tagged", "tag", "--list"); got != "v0.1.0\nv0.2.0" {
		t.Errorf("tags = %q, want v0.1.0 and v0.2.0", got)
	}
	if got := c.mustGit(t, "tagged", "cat-file", "-t", "v0.2.0"); got != "tag" {
		t.Errorf("v0.2.0 is a %s, want an annotated tag", got)
	}
}

func TestGitCloneEmpty(t *testing.T) {
	f := start(t)
	c := newGitClient(t, f)
	out := c.mustGit(t, "", "clone", c.url("empty"), "empty")
	if !strings.Contains(out, "empty repository") {
		t.Errorf("clone said %q, want it to note the repository is empty", out)
	}
}

// TestGitClonePrivate checks the admin clones a private repository with
// git, and anyone else is told it does not exist.
func TestGitClonePrivate(t *testing.T) {
	f := start(t)
	admin := newGitClientWith(t, f, f.admin)
	admin.mustGit(t, "", "clone", "-q", admin.url("hidden"), "hidden")
	if got := admin.mustGit(t, "hidden", "rev-parse", "HEAD"); got != f.heads["hidden"] {
		t.Errorf("HEAD = %s, want %s", got, f.heads["hidden"])
	}
	c := newGitClient(t, f)
	if out, err := c.git(t, "", "clone", c.url("hidden"), "hidden"); err == nil || !strings.Contains(out, "sshtash: repository not found") {
		t.Errorf("clone by another key: %v, %q", err, out)
	}
}

func TestGitLsRemote(t *testing.T) {
	f := start(t)
	c := newGitClient(t, f)
	out := c.mustGit(t, "", "ls-remote", c.url("team/linear"))
	if !strings.Contains(out, f.heads["team/linear"]+"\tHEAD") {
		t.Errorf("ls-remote = %q, want HEAD at %s", out, f.heads["team/linear"])
	}
}

func TestGitRefused(t *testing.T) {
	f := start(t)
	c := newGitClient(t, f)

	out, err := c.git(t, "", "clone", c.url("nope"), "nope")
	if err == nil || !strings.Contains(out, "sshtash: repository not found") {
		t.Errorf("clone of a missing repository: %v, %q", err, out)
	}

	c.mustGit(t, "", "clone", "-q", c.url("team/linear"), "work")
	c.mustGit(t, "work", "-c", "user.name=t", "-c", "user.email=t@example.com",
		"commit", "-q", "--allow-empty", "-m", "more")
	out, err = c.git(t, "work", "push", "origin", "HEAD")
	if err == nil || !strings.Contains(out, "sshtash: only the admin may push") {
		t.Errorf("push: %v, %q", err, out)
	}
}

// pushFixture is a server over a catalog that changes, holding "proj", an
// empty public repository, and "secret", an empty private one; with the
// admin's git client, and a client of someone else.
type pushFixture struct {
	*fixture
	svc          *metadata.Service
	fs           billy.Filesystem
	pool         *git.Pool
	manage       *repos.Manager
	admin, other *gitClient
}

func startPush(t *testing.T) *pushFixture {
	t.Helper()
	return startPushIn(t, memfs.New())
}

// startPushIn is startPush storing the repositories in fs.
func startPushIn(t *testing.T, fs billy.Filesystem) *pushFixture {
	t.Helper()
	return startPushWith(t, fs, nil)
}

// withChanged is manage telling plugins, if any, of what it changes, as
// host.Host.Manager does.
func withChanged(manage *repos.Manager, plugins server.Plugins) *repos.Manager {
	if p, ok := plugins.(interface{ Changed(string, repos.Changes) }); ok {
		return manage.WithChanged(p.Changed)
	}
	return manage
}

// startPushWith is startPushIn with plugins.
func startPushWith(t *testing.T, fs billy.Filesystem, plugins server.Plugins) *pushFixture {
	t.Helper()
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(store)
	pool := git.NewPool(fs, git.Limits{})
	manage := repos.New(svc, pool)
	for _, c := range []repos.Change{{Name: "proj"}, {Name: "secret", Private: true}} {
		if _, err := manage.Create(t.Context(), c); err != nil {
			t.Fatal(err)
		}
	}
	key := newClientKey(t)
	policy, err := access.New([]string{key.line}, nil)
	if err != nil {
		t.Fatal(err)
	}
	f := serve(t, server.Options{
		Access:  policy,
		Repos:   svc,
		Pool:    pool,
		Manage:  withChanged(manage, plugins),
		Plugins: plugins,
	})
	p := &pushFixture{fixture: f, svc: svc, fs: fs, pool: pool, manage: manage, admin: newGitClientWith(t, f, key), other: newGitClient(t, f)}
	p.admin.mustGit(t, "", "init", "-q", "-b", "main", "work")
	return p
}

// commit commits a change in the admin's work tree, and returns its hash.
func (p *pushFixture) commit(t *testing.T, msg string) string {
	t.Helper()
	path := filepath.Join(p.admin.dir, "work", "file")
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Fatal(err)
	}
	_, _ = f.WriteString(msg + "\n")
	_ = f.Close()
	p.admin.mustGit(t, "work", "add", "file")
	p.admin.mustGit(t, "work", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "-m", msg)
	return p.admin.mustGit(t, "work", "rev-parse", "HEAD")
}

// head is what the server's repository name has at ref.
func (p *pushFixture) head(t *testing.T, name, ref string) string {
	t.Helper()
	out := p.admin.mustGit(t, "", "ls-remote", p.admin.url(name), ref)
	hash, _, _ := strings.Cut(out, "\t")
	return hash
}

// TestGitPush checks the admin pushes, over each protocol version, and that
// what was pushed is served to others and recorded as the repository's last
// update.
func TestGitPush(t *testing.T) {
	p := startPush(t)
	before, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	p.admin.mustGit(t, "work", "remote", "add", "origin", p.admin.url("proj"))

	for _, version := range []string{"0", "1", "2"} {
		want := p.commit(t, "over version "+version)
		p.admin.mustGit(t, "work", "-c", "protocol.version="+version, "push", "-q", "origin", "main")
		if got := p.head(t, "proj", "refs/heads/main"); got != want {
			t.Errorf("version %s: main = %s, want %s", version, got, want)
		}
	}

	// Others clone what was pushed, HEAD and all.
	p.other.mustGit(t, "", "clone", "-q", p.other.url("proj"), "proj")
	if got, want := p.other.mustGit(t, "proj", "rev-parse", "HEAD"), p.admin.mustGit(t, "work", "rev-parse", "HEAD"); got != want {
		t.Errorf("cloned HEAD = %s, want %s", got, want)
	}
	p.other.mustGit(t, "proj", "fsck", "--strict")
	after, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	if !after.LastUpdate.After(before.LastUpdate) {
		t.Errorf("LastUpdate %v, not after %v", after.LastUpdate, before.LastUpdate)
	}
	r, err := git.Open(p.fs, after.Path)
	if err != nil {
		t.Fatal(err)
	}
	if head := r.Head(); head == nil || head.Subject != "over version 2" {
		t.Errorf("the repository's HEAD is %+v", head)
	}
}

// TestGitPushRefs checks the admin's pushes of tags and branches, forced
// ones and deletions, and to a private repository.
func TestGitPushRefs(t *testing.T) {
	p := startPush(t)
	p.admin.mustGit(t, "work", "remote", "add", "origin", p.admin.url("proj"))
	first := p.commit(t, "first")
	p.admin.mustGit(t, "work", "tag", "v1")
	p.admin.mustGit(t, "work", "push", "-q", "origin", "main", "v1", "main:feature")
	if p.head(t, "proj", "refs/tags/v1") != first || p.head(t, "proj", "refs/heads/feature") != first {
		t.Errorf("the tag and the branch were not pushed")
	}

	// Rewritten, main is refused unless forced.
	p.admin.mustGit(t, "work", "-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--amend", "-m", "rewritten")
	rewritten := p.admin.mustGit(t, "work", "rev-parse", "HEAD")
	if out, err := p.admin.git(t, "work", "push", "origin", "main"); err == nil {
		t.Errorf("a non-fast-forward push went through: %s", out)
	}
	p.admin.mustGit(t, "work", "push", "-q", "--force", "origin", "main")
	if got := p.head(t, "proj", "refs/heads/main"); got != rewritten {
		t.Errorf("forced: main = %s, want %s", got, rewritten)
	}

	p.admin.mustGit(t, "work", "push", "-q", "origin", ":feature")
	if got := p.head(t, "proj", "refs/heads/feature"); got != "" {
		t.Errorf("deleted, feature is at %s", got)
	}

	p.admin.mustGit(t, "work", "push", "-q", p.admin.url("secret"), "main")
	if got := p.head(t, "secret", "refs/heads/main"); got != rewritten {
		t.Errorf("secret: main = %s, want %s", got, rewritten)
	}
}

// TestGitPushRefused checks no one but the admin pushes: to a public
// repository they are told so, and a private one does not exist for them.
func TestGitPushRefused(t *testing.T) {
	p := startPush(t)
	p.commit(t, "mine")
	// The other client pushes the admin's work.
	work := filepath.Join(p.admin.dir, "work")
	for name, says := range map[string]string{
		"proj":   "sshtash: only the admin may push",
		"secret": "sshtash: repository not found",
		"nope":   "sshtash: repository not found",
	} {
		out, err := p.other.git(t, "", "-C", work, "push", p.other.url(name), "main")
		if err == nil || !strings.Contains(out, says) {
			t.Errorf("push to %s: %v, %q; want %q", name, err, out, says)
		}
	}
	if got := p.head(t, "proj", "refs/heads/main"); got != "" {
		t.Errorf("proj has main at %s", got)
	}
}

// failingFS is fs, failing to remove what ends with name.
type failingFS struct {
	billy.Filesystem
	name string
}

func (f failingFS) Chroot(p string) (billy.Filesystem, error) {
	c, err := f.Filesystem.Chroot(p)
	if err != nil {
		return nil, err
	}
	return failingFS{c, f.name}, nil
}

func (f failingFS) Remove(p string) error {
	if strings.HasSuffix(p, f.name) {
		return errors.New("the disk failed")
	}
	return f.Filesystem.Remove(p)
}

// TestGitPushFailsPartway checks a push that fails after some of its refs
// were written is recorded as the repository's last update and told to the
// plugins, as one that went through is; one that changed nothing is not.
func TestGitPushFailsPartway(t *testing.T) {
	plugins := &refusing{}
	p := startPushWith(t, failingFS{memfs.New(), "refs/heads/doomed"}, plugins)
	p.admin.mustGit(t, "work", "remote", "add", "origin", p.admin.url("proj"))
	p.commit(t, "first")
	p.admin.mustGit(t, "work", "push", "-q", "origin", "main", "main:doomed")
	told := func() int {
		plugins.mu.Lock()
		defer plugins.mu.Unlock()
		return len(plugins.changed)
	}
	updated := func() time.Time {
		t.Helper()
		repo, err := p.svc.Get(t.Context(), "proj")
		if err != nil {
			t.Fatal(err)
		}
		return repo.LastUpdate
	}

	before := updated()
	if out, err := p.admin.git(t, "work", "push", "origin", ":doomed"); err == nil {
		t.Errorf("a push that failed went through: %s", out)
	}
	if after := updated(); !after.Equal(before) {
		t.Errorf("a push that changed nothing: LastUpdate %v, was %v", after, before)
	}
	if n := told(); n != 1 {
		t.Errorf("a push that changed nothing: told %d times, want only the first push's", n)
	}

	second := p.commit(t, "second")
	if out, err := p.admin.git(t, "work", "push", "origin", "main", ":doomed"); err == nil || !strings.Contains(out, "main -> main") || !strings.Contains(out, "[remote rejected] doomed") {
		t.Errorf("a push that failed partway: %v, %q", err, out)
	}
	if got := p.head(t, "proj", "refs/heads/main"); got != second {
		t.Fatalf("main = %q, want %s written before the push failed", got, second)
	}
	if after := updated(); !after.After(before) {
		t.Errorf("a push that failed partway: LastUpdate %v, was %v", after, before)
	}
	if n := told(); n != 2 {
		t.Errorf("a push that failed partway: told %d times, want 2", n)
	}
}

// TestGitPushConcurrently checks pushes to one repository at once all land.
func TestGitPushConcurrently(t *testing.T) {
	p := startPush(t)
	want := p.commit(t, "base")
	var wg sync.WaitGroup
	errs := make(chan string, 4)
	for i := range 4 {
		wg.Go(func() {
			branch := fmt.Sprintf("main:b%d", i)
			if out, err := p.admin.git(t, "work", "push", "-q", p.admin.url("proj"), branch); err != nil {
				errs <- branch + ": " + out
			}
		})
	}
	wg.Wait()
	close(errs)
	for e := range errs {
		t.Error(e)
	}
	for i := range 4 {
		if got := p.head(t, "proj", fmt.Sprintf("refs/heads/b%d", i)); got != want {
			t.Errorf("b%d = %q, want %s", i, got, want)
		}
	}
}

// TestGitPushWaits checks a push to a repository waits while another is
// pushed to it, and fetches do not.
func TestGitPushWaits(t *testing.T) {
	p := startPush(t)
	want := p.commit(t, "waited")
	repo, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	unlock := p.hold(t, repo.Path)
	defer unlock()

	done := make(chan string, 1)
	go func() {
		out, err := p.admin.git(t, "work", "push", "-q", p.admin.url("proj"), "main")
		if err != nil {
			out = "failed: " + out
		}
		done <- out
	}()
	p.waitHeld(t, repo.Path, 2)
	select {
	case out := <-done:
		t.Fatalf("the push did not wait: %q", out)
	default:
	}
	// Fetching goes on meanwhile.
	p.other.mustGit(t, "", "ls-remote", p.other.url("proj"))

	unlock()
	select {
	case out := <-done:
		if strings.HasPrefix(out, "failed") {
			t.Fatal(out)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the push did not go on once the other was done")
	}
	if got := p.head(t, "proj", "refs/heads/main"); got != want {
		t.Errorf("main = %s, want %s", got, want)
	}
}

// TestGitPushShownInTUI checks what is pushed shows in the TUI: in a
// repository opened before the push, once it is opened again.
func TestGitPushShownInTUI(t *testing.T) {
	p := startPush(t)
	_, _, term := p.openTUI(t)
	term.waitFor(t, shows("Your TTY:"), "(querying…)")
	term.press(t, "\r")
	term.waitFor(t, shows("Repositories", "proj"))
	term.press(t, "\r")
	term.waitFor(t, shows("This repository is not initialized."))

	p.commit(t, "shown in the TUI")
	p.admin.mustGit(t, "work", "push", "-q", p.admin.url("proj"), "main")

	term.press(t, "q")
	term.waitFor(t, shows("Repositories"), "not initialized")
	term.press(t, "\r")
	term.waitFor(t, shows("shown in the TUI"), "not initialized")
}

// hold locks the repository at rel, as a push under way would, until the
// returned func is called; or the test ends.
func (p *pushFixture) hold(t *testing.T, rel string) func() {
	t.Helper()
	unlock, err := p.pool.Lock(t.Context(), rel)
	if err != nil {
		t.Fatal(err)
	}
	once := sync.OnceFunc(unlock)
	t.Cleanup(once)
	return once
}

// waitHeld waits until the repository at rel is held or waited for by
// want, as a push over the wire reaching its lock cannot be observed any
// other way; it fails the test if it does not within a few seconds.
func (p *pushFixture) waitHeld(t *testing.T, rel string, want int) {
	t.Helper()
	for deadline := time.Now().Add(5 * time.Second); ; {
		if p.pool.Waiters(rel) >= want {
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s not held by %d after 5s", rel, want)
		}
		time.Sleep(time.Millisecond)
	}
}

// TestGitPushAndDelete checks a repository is not deleted while it is
// pushed to, and a push that waited for its repository to be deleted
// finds it gone, rather than writing to where it was.
func TestGitPushAndDelete(t *testing.T) {
	p := startPush(t)
	repo, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	unlock := p.hold(t, repo.Path)
	deleted := make(chan error, 1)
	go func() { deleted <- p.manage.Delete(t.Context(), "proj") }()
	p.waitHeld(t, repo.Path, 2)
	select {
	case err := <-deleted:
		t.Fatalf("deleted during a push: %v", err)
	default:
	}
	unlock()
	if err := <-deleted; err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := p.fs.Lstat(repo.Path); err == nil {
		t.Error("the storage is still there")
	}

	p.commit(t, "late")
	secret, err := p.svc.Get(t.Context(), "secret")
	if err != nil {
		t.Fatal(err)
	}
	unlock = p.hold(t, secret.Path)
	pushed := make(chan string, 1)
	go func() {
		out, _ := p.admin.git(t, "work", "push", p.admin.url("secret"), "main")
		pushed <- out
	}()
	// Held by hold and the push waiting on it: the push has reached the lock.
	p.waitHeld(t, secret.Path, 2)
	// Out of the catalog while the push waits, as Delete would take it.
	if err := p.svc.Delete(t.Context(), "secret"); err != nil {
		t.Fatal(err)
	}
	unlock()
	if out := <-pushed; !strings.Contains(out, "sshtash: repository not found") {
		t.Errorf("the push went on: %q", out)
	}
	r, err := git.Open(p.fs, secret.Path)
	if err != nil {
		t.Fatal(err)
	}
	if bs, _ := r.Branches(t.Context()); len(bs) != 0 {
		t.Errorf("the push wrote %v", bs)
	}
}

// TestGitReadsDuringPushes checks the shared handle is read, by clients
// and the TUI's calls alike, while pushes land through it: run with -race.
func TestGitReadsDuringPushes(t *testing.T) {
	// On disk: memfs is not for use by more than one goroutine at once.
	p := startPushIn(t, osfs.New(t.TempDir(), osfs.WithBoundOS()))
	p.commit(t, "first")
	p.admin.mustGit(t, "work", "push", "-q", p.admin.url("proj"), "main")
	repo, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	stop := make(chan struct{})
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			for n := 0; ; n++ {
				select {
				case <-stop:
					return
				default:
				}
				if i < 2 {
					dir := fmt.Sprintf("clone%d-%d", i, n)
					if out, err := p.other.git(t, "", "clone", "-q", p.other.url("proj"), dir); err != nil {
						t.Errorf("clone: %v, %s", err, out)
						return
					}
					continue
				}
				r, err := p.pool.Open(repo.Path)
				if err != nil {
					t.Error(err)
					return
				}
				if _, err := r.Tags(t.Context()); err != nil {
					t.Error(err)
				}
				if c, err := r.Commit(t.Context(), "main"); err != nil {
					t.Error(err)
				} else if _, err := r.Tree(t.Context(), c.Hash, ""); err != nil {
					t.Error(err)
				}
			}
		})
	}
	const pushes = 10
	for i := range pushes {
		p.commit(t, fmt.Sprint("push ", i))
		p.admin.mustGit(t, "work", "tag", fmt.Sprint("v", i))
		p.admin.mustGit(t, "work", "push", "-q", p.admin.url("proj"), "main", fmt.Sprint("v", i))
	}
	close(stop)
	wg.Wait()
	r, _ := p.pool.Open(repo.Path)
	if tags, err := r.Tags(t.Context()); err != nil || len(tags) != pushes {
		t.Errorf("tags %v, %v; want %d", tags, err, pushes)
	}
}

// refusing is server.Plugins refusing pushes to refs/heads/frozen, and keeping
// what it was asked and told.
type refusing struct {
	mu      sync.Mutex
	asked   []git.RefUpdate
	changed []string
}

func (r *refusing) PreReceive(_ context.Context, repo metadata.Repo, u git.RefUpdate) error {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.asked = append(r.asked, u)
	if u.Name == "refs/heads/frozen" {
		return errors.New("frozen: " + repo.Name + " keeps it")
	}
	return nil
}

func (r *refusing) Changed(id string, what repos.Changes) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if what != repos.ChangedRefs {
		id += " (not its refs)" // a push changes them
	}
	r.changed = append(r.changed, id)
}

func (r *refusing) Tabs(context.Context, ext.TabContext) []ext.Tab { return nil }

func (r *refusing) Sections(context.Context, ext.TabContext) []ext.Section { return nil }

func (r *refusing) Relabeled(context.Context, tea.Msg) tea.Cmd { return nil }

func (r *refusing) Export(context.Context, metadata.Repo, access.Viewer, address.Item, io.Writer) error {
	return plugin.ErrNotMine
}

func (r *refusing) Labels(context.Context, []metadata.Repo, access.Viewer) map[string][]ext.Label {
	return nil
}

// TestGitPushPlugins checks the plugins are asked about each ref pushed,
// may refuse one, telling the client why while the others go on, and are
// told of the repository pushed to.
func TestGitPushPlugins(t *testing.T) {
	plugins := &refusing{}
	p := startPushWith(t, memfs.New(), plugins)
	proj, err := p.svc.Get(t.Context(), "proj")
	if err != nil {
		t.Fatal(err)
	}
	p.admin.mustGit(t, "work", "remote", "add", "origin", p.admin.url("proj"))
	head := p.commit(t, "first")
	out, err := p.admin.git(t, "work", "push", "origin", "main", "main:frozen")
	if err == nil || !strings.Contains(out, "frozen: proj keeps it") {
		t.Errorf("push: %v, %q", err, out)
	}
	if got := p.head(t, "proj", "refs/heads/main"); got != head {
		t.Errorf("main = %q, want %s", got, head)
	}
	if got := p.head(t, "proj", "refs/heads/frozen"); got != "" {
		t.Errorf("the refused ref is at %s", got)
	}
	plugins.mu.Lock()
	defer plugins.mu.Unlock()
	names := make([]string, len(plugins.asked))
	for i, u := range plugins.asked {
		names[i] = u.Name
		if u.Old != "" || u.New != head {
			t.Errorf("asked %+v, want a creation at %s", u, head)
		}
	}
	slices.Sort(names)
	if !slices.Equal(names, []string{"refs/heads/frozen", "refs/heads/main"}) {
		t.Errorf("asked about %v", names)
	}
	if !slices.Equal(plugins.changed, []string{proj.Path}) {
		t.Errorf("told %v, want %s", plugins.changed, proj.Path)
	}
}
