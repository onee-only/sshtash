// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/storage"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func TestResolveCommit(t *testing.T) {
	r := openFileTree(t)
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}

	// Uppercase a prefix long enough to hold a letter, so it differs from
	// the lowercase form.
	upper := MinPrefixLen
	for !strings.ContainsAny(head.Hash[:upper], "abcdef") {
		upper++
	}

	for name, prefix := range map[string]string{
		"full":      head.Hash,
		"short":     head.Hash[:7],
		"minimum":   head.Hash[:MinPrefixLen],
		"odd":       head.Hash[:5],
		"uppercase": strings.ToUpper(head.Hash[:upper]),
	} {
		c, err := r.ResolveCommit(t.Context(), prefix)
		if err != nil {
			t.Errorf("%s: ResolveCommit(%q): %v", name, prefix, err)
			continue
		}
		if c.Hash != head.Hash {
			t.Errorf("%s: ResolveCommit(%q) = %s, want %s", name, prefix, c.Hash, head.Hash)
		}
	}
}

func TestResolveCommitBadPrefix(t *testing.T) {
	r := openFileTree(t)
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}

	for _, prefix := range []string{
		"",
		head.Hash[:MinPrefixLen-1], // too short, though it is a real prefix
		head.Hash + "0",            // too long
		"zzzz",
		"HEAD",
		"main",
		head.Hash[:7] + "~1", // no revision expressions
	} {
		if c, err := r.ResolveCommit(t.Context(), prefix); !errors.Is(err, ErrBadPrefix) {
			t.Errorf("ResolveCommit(%q) = %v, %v; want ErrBadPrefix", prefix, c, err)
		}
	}
}

// TestResolveCommitIgnoresOtherObjects resolves the hashes of a tree and a
// blob, which name objects but not commits.
func TestResolveCommitIgnoresOtherObjects(t *testing.T) {
	r := openFileTree(t)

	for name, hash := range map[string]string{
		"tree":    entryHash(t, r, "", "internal"),
		"blob":    entryHash(t, r, "", "go.mod"),
		"missing": "0123456789abcdef0123456789abcdef01234567",
	} {
		for _, prefix := range []string{hash, hash[:10]} {
			if c, err := r.ResolveCommit(t.Context(), prefix); !errors.Is(err, ErrResolve) {
				t.Errorf("%s: ResolveCommit(%q) = %v, %v; want ErrResolve", name, prefix, c, err)
			}
		}
	}
}

// ambiguousRepo commits until two commits share their first MinPrefixLen hex
// digits, and returns the repository with those two hashes. Fixture times are
// fixed, so the hashes, and how many commits it takes, are the same each run.
func ambiguousRepo(t *testing.T) (*Repository, string, string) {
	t.Helper()
	fs := memfs.New()
	b := git_util.NewBareRepo(fs, "repo")
	seen := map[string]string{}
	for i := range 5000 {
		h := b.Write("f.txt", fmt.Sprintf("%d\n", i)).Commit(fmt.Sprintf("commit %d", i)).Head().String()
		if err := b.Err(); err != nil {
			t.Fatalf("commit %d: %v", i, err)
		}
		if other, ok := seen[h[:MinPrefixLen]]; ok {
			r, err := Open(fs, "repo")
			if err != nil {
				t.Fatalf("Open: %v", err)
			}
			return r, other, h
		}
		seen[h[:MinPrefixLen]] = h
	}
	t.Fatal("no two commits share a prefix")
	return nil, "", ""
}

func TestResolveCommitAmbiguous(t *testing.T) {
	r, a, b := ambiguousRepo(t)

	if c, err := r.ResolveCommit(t.Context(), a[:MinPrefixLen]); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("ResolveCommit(%q) = %v, %v; want ErrAmbiguous (%s, %s)", a[:MinPrefixLen], c, err, a, b)
	}
	// A longer prefix tells them apart.
	n := MinPrefixLen
	for a[:n] == b[:n] {
		n++
	}
	for _, want := range []string{a, b} {
		if c, err := r.ResolveCommit(t.Context(), want[:n]); err != nil || c.Hash != want {
			t.Errorf("ResolveCommit(%q) = %v, %v; want %s", want[:n], c, err, want)
		}
	}
}

// plainStorer hides the filesystem storage's prefix lookup, so ResolveCommit
// takes the path for storage that cannot list hashes by prefix.
type plainStorer struct{ storage.Storer }

func TestResolveCommitWithoutPrefixLookup(t *testing.T) {
	fast, a, b := ambiguousRepo(t)
	gr, err := gogit.Open(plainStorer{fast.repo.Storer}, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	r := &Repository{repo: gr}

	if _, err := r.ResolveCommit(t.Context(), a[:MinPrefixLen]); !errors.Is(err, ErrAmbiguous) {
		t.Errorf("ResolveCommit(%q) error = %v, want ErrAmbiguous", a[:MinPrefixLen], err)
	}
	if c, err := r.ResolveCommit(t.Context(), b[:12]); err != nil || c.Hash != b {
		t.Errorf("ResolveCommit(%q) = %v, %v; want %s", b[:12], c, err, b)
	}
}

func TestCommitRef(t *testing.T) {
	r := openFileTree(t)
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	ref := CommitRef(head.Hash)
	if ref.Kind != RefCommit || ref.Full != head.Hash || ref.Name != head.Hash[:7] {
		t.Errorf("CommitRef = %+v", ref)
	}
	// The Full name resolves like any other ref's.
	if c, err := r.Commit(t.Context(), ref.Full); err != nil || c.Hash != head.Hash {
		t.Errorf("Commit(%s) = %v, %v", ref.Full, c, err)
	}
}
