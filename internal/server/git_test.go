// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
)

// requireGit is the environment variable that makes a missing git or ssh
// fail the tests that run them, rather than skip them: set it to 1 where
// they must run, so that they cannot pass by not running.
const requireGit = "SSHTASH_REQUIRE_GIT"

// gitClient runs the git and ssh binaries against a fixture server, skipping
// the test when either is missing (failing it if requireGit is set). It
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
	for _, bin := range []string{"git", "ssh"} {
		if _, err := exec.LookPath(bin); err != nil {
			if os.Getenv(requireGit) == "1" {
				t.Fatalf("%s not installed, and %s=1", bin, requireGit)
			}
			t.Skipf("%s not installed (set %s=1 to fail instead)", bin, requireGit)
		}
	}
	_, port, err := net.SplitHostPort(f.addr)
	if err != nil {
		t.Fatal(err)
	}
	// No user or system configuration, of git or ssh, takes part.
	sshCmd := "ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=no" +
		" -o UserKnownHostsFile=/dev/null -o LogLevel=ERROR" +
		" -o IdentitiesOnly=yes -i " + key.path + " -p " + port
	env := append(os.Environ(),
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
	if err == nil || !strings.Contains(out, "sshtash: repositories are read-only") {
		t.Errorf("push: %v, %q", err, out)
	}
}
