// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func TestBranches(t *testing.T) {
	fs := memfs.New()
	b := git_util.Branched(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Branched: %v", err)
	}
	def := b.DefaultBranch()

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	branches, err := r.Branches()
	if err != nil {
		t.Fatalf("Branches: %v", err)
	}

	got := map[string]Ref{}
	for _, ref := range branches {
		if ref.Kind != RefBranch {
			t.Errorf("branch %q: Kind = %d, want RefBranch", ref.Name, ref.Kind)
		}
		if ref.Hash == "" {
			t.Errorf("branch %q: empty Hash", ref.Name)
		}
		got[ref.Name] = ref
	}

	for _, want := range []string{def, "feature/widget"} {
		if _, ok := got[want]; !ok {
			t.Errorf("Branches() missing %q; got %v", want, got)
		}
	}

	// Results must be sorted by name.
	for i := 1; i < len(branches); i++ {
		if branches[i-1].Name > branches[i].Name {
			t.Errorf("Branches() not sorted: %q before %q", branches[i-1].Name, branches[i].Name)
		}
	}
}

func TestTags(t *testing.T) {
	fs := memfs.New()
	if err := git_util.Tagged(fs, "repo").Err(); err != nil {
		t.Fatalf("Tagged: %v", err)
	}

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	tags, err := r.Tags()
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}

	got := map[string]Ref{}
	for _, ref := range tags {
		if ref.Kind != RefTag {
			t.Errorf("tag %q: Kind = %d, want RefTag", ref.Name, ref.Kind)
		}
		got[ref.Name] = ref
	}

	// v0.1.0 is lightweight, v0.2.0 annotated: both must appear, and the
	// annotated tag's Hash must peel to a real commit (resolvable by Commit).
	for _, want := range []string{"v0.1.0", "v0.2.0"} {
		ref, ok := got[want]
		if !ok {
			t.Fatalf("Tags() missing %q; got %v", want, got)
		}
		if ref.Hash == "" {
			t.Errorf("tag %q: empty Hash", want)
		}
	}
}

func TestCommitResolvesRevisions(t *testing.T) {
	fs := memfs.New()
	b := git_util.Tagged(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Tagged: %v", err)
	}
	def := b.DefaultBranch()

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	// The annotated tag v0.2.0 was created at the "release 0.2.0" commit.
	ann, err := r.Commit("v0.2.0")
	if err != nil {
		t.Fatalf("Commit(v0.2.0): %v", err)
	}
	if ann.Subject != "release 0.2.0" {
		t.Errorf("Commit(v0.2.0).Subject = %q, want %q", ann.Subject, "release 0.2.0")
	}

	// HEAD, the default branch, and the full hash must all resolve to the
	// same tip commit.
	head, err := r.Commit("HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	byBranch, err := r.Commit(def)
	if err != nil {
		t.Fatalf("Commit(%s): %v", def, err)
	}
	byHash, err := r.Commit(head.Hash)
	if err != nil {
		t.Fatalf("Commit(%s): %v", head.Hash, err)
	}
	if head.Hash != byBranch.Hash || head.Hash != byHash.Hash {
		t.Errorf("HEAD/%s/hash disagree: %q %q %q", def, head.Hash, byBranch.Hash, byHash.Hash)
	}
	if head.Hash != ann.Hash {
		t.Errorf("HEAD %q != v0.2.0 %q (annotated tag should be repo tip)", head.Hash, ann.Hash)
	}
}

func TestCommitUnknownRevision(t *testing.T) {
	fs := memfs.New()
	if err := git_util.Tagged(fs, "repo").Err(); err != nil {
		t.Fatalf("Tagged: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	if _, err := r.Commit("does-not-exist"); !errors.Is(err, ErrResolve) {
		t.Errorf("Commit(unknown) error = %v, want ErrResolve", err)
	}
}
