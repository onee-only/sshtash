// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6/plumbing"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/require"
)

// TestPoolSeesRepack checks a pool's handle reads what another process
// repacked, its loose objects and its packs alike, the packs it knew of
// gone.
func TestPoolSeesRepack(t *testing.T) {
	require.Binaries(t, "git")
	root := t.TempDir()
	fs := osfs.New(root, osfs.WithBoundOS())
	b := git_util.LinearHistory(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("fixture: %v", err)
	}
	gitDir := filepath.Join(root, "repo")
	git := func(args ...string) string {
		t.Helper()
		cmd := exec.Command("git", append([]string{"--git-dir", gitDir}, args...)...)
		cmd.Env = append(require.GitEnv(), "GIT_CONFIG_NOSYSTEM=1", "HOME="+root,
			"GIT_AUTHOR_NAME=a", "GIT_AUTHOR_EMAIL=a@example.org", "GIT_COMMITTER_NAME=a", "GIT_COMMITTER_EMAIL=a@example.org")
		var stderr strings.Builder
		cmd.Stderr = &stderr
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, stderr.String())
		}
		return strings.TrimSpace(string(out))
	}

	r, err := NewPool(fs, Limits{}).Open("repo")
	if err != nil {
		t.Fatal(err)
	}
	read := func(when string, hashes ...string) {
		t.Helper()
		for _, h := range hashes {
			if _, err := r.repo.CommitObject(plumbing.NewHash(h)); err != nil {
				t.Errorf("%s: commit %s: %v", when, h, err)
			}
		}
	}
	first := b.Head().String()
	read("before", first) // the packs indexed, as they were

	// Packed, and the loose objects pruned.
	git("repack", "-a", "-d")
	git("prune-packed")
	read("after the first repack", first)

	// A commit more, then all of it in a pack of its own, the old one gone.
	tree := git("rev-parse", first+"^{tree}")
	second := git("commit-tree", tree, "-p", first, "-m", "more")
	git("update-ref", "HEAD", second)
	git("repack", "-a", "-d")
	git("prune-packed")
	read("after the second repack", first, second)
}
