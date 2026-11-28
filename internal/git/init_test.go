// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"io"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-billy/v6/util"
)

// TestInit checks that Init makes an empty bare repository Open reads, with
// HEAD naming the default branch and no branches yet.
func TestInit(t *testing.T) {
	fs := memfs.New()
	if err := Init(fs, "repos/new.git"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	f, err := fs.Open("repos/new.git/HEAD")
	if err != nil {
		t.Fatalf("no HEAD: %v", err)
	}
	head, _ := io.ReadAll(f)
	_ = f.Close()
	if got := strings.TrimSpace(string(head)); got != "ref: refs/heads/"+DefaultBranch {
		t.Errorf("HEAD = %q, want the default branch", got)
	}
	if _, err := fs.Stat("repos/new.git/.git"); err == nil {
		t.Error("the repository has a .git directory, want it bare")
	}

	r, err := Open(fs, "repos/new.git")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.HeadRef(t.Context()); !errors.Is(err, ErrNoHead) {
		t.Errorf("HeadRef err = %v, want ErrNoHead", err)
	}
	if bs, err := r.Branches(t.Context()); err != nil || len(bs) != 0 {
		t.Errorf("Branches = %v, %v; want none", bs, err)
	}
}

// TestInitRefusesExisting checks that Init leaves alone whatever is at its
// path: a repository, a directory or a file.
func TestInitRefusesExisting(t *testing.T) {
	fs := memfs.New()
	if err := Init(fs, "taken"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	if err := fs.MkdirAll("dir", 0o755); err != nil {
		t.Fatal(err)
	}
	if err := util.WriteFile(fs, "file", []byte("keep"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"taken", "dir", "file"} {
		if err := Init(fs, rel); !errors.Is(err, ErrExists) {
			t.Errorf("Init(%s) err = %v, want ErrExists", rel, err)
		}
	}
	if got, _ := util.ReadFile(fs, "file"); string(got) != "keep" {
		t.Errorf("file = %q, want it untouched", got)
	}
	if entries, _ := fs.ReadDir("dir"); len(entries) != 0 {
		t.Errorf("dir holds %d entries, want it untouched", len(entries))
	}
}

// readOnly is a filesystem whose directories can be made, but whose files
// cannot be written.
type readOnly struct{ billy.Filesystem }

func (r readOnly) OpenFile(name string, flag int, perm os.FileMode) (billy.File, error) {
	if flag&(os.O_WRONLY|os.O_RDWR|os.O_CREATE) != 0 {
		return nil, os.ErrPermission
	}
	return r.Filesystem.OpenFile(name, flag, perm)
}

func (r readOnly) Create(name string) (billy.File, error) { return nil, os.ErrPermission }

func (r readOnly) TempFile(string, string) (billy.File, error) { return nil, os.ErrPermission }

func (r readOnly) Chroot(path string) (billy.Filesystem, error) {
	fs, err := r.Filesystem.Chroot(path)
	return readOnly{fs}, err
}

// TestInitFailsClean checks Init leaves nothing behind when the repository
// cannot be made, so its path is free again.
func TestInitFailsClean(t *testing.T) {
	fs := memfs.New()
	if err := Init(readOnly{fs}, "repos/new.git"); err == nil || errors.Is(err, ErrExists) {
		t.Fatalf("Init on a read-only filesystem: %v", err)
	}
	if _, err := fs.Lstat("repos/new.git"); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("left behind: %v", err)
	}
	if err := Init(fs, "repos/new.git"); err != nil {
		t.Errorf("Init after: %v", err)
	}
}

// TestInitIsGit checks that git itself takes what Init makes on disk for a
// bare repository on the default branch.
func TestInitIsGit(t *testing.T) {
	if _, err := exec.LookPath("git"); err != nil {
		if os.Getenv("SSHTASH_REQUIRE_GIT") != "" {
			t.Fatal("git is required but not installed")
		}
		t.Skip("git is not installed")
	}
	root := t.TempDir()
	if err := Init(osfs.New(root, osfs.WithBoundOS()), "new.git"); err != nil {
		t.Fatalf("Init: %v", err)
	}
	gitDir := filepath.Join(root, "new.git")
	for args, want := range map[string]string{
		"rev-parse --is-bare-repository": "true",
		"symbolic-ref HEAD":              "refs/heads/" + DefaultBranch,
	} {
		cmd := exec.Command("git", append([]string{"--git-dir", gitDir}, strings.Fields(args)...)...)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+root)
		out, err := cmd.CombinedOutput()
		if got := strings.TrimSpace(string(out)); err != nil || got != want {
			t.Errorf("git %s = %q, %v; want %q", args, got, err, want)
		}
	}
}
