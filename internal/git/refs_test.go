// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"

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

	branches, err := r.Branches(t.Context())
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

	tags, err := r.Tags(t.Context())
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
	ann, err := r.Commit(t.Context(), "v0.2.0")
	if err != nil {
		t.Fatalf("Commit(v0.2.0): %v", err)
	}
	if ann.Subject != "release 0.2.0" {
		t.Errorf("Commit(v0.2.0).Subject = %q, want %q", ann.Subject, "release 0.2.0")
	}

	// HEAD, the default branch, and the full hash must all resolve to the
	// same tip commit.
	head, err := r.Commit(t.Context(), "HEAD")
	if err != nil {
		t.Fatalf("Commit(HEAD): %v", err)
	}
	byBranch, err := r.Commit(t.Context(), def)
	if err != nil {
		t.Fatalf("Commit(%s): %v", def, err)
	}
	byHash, err := r.Commit(t.Context(), head.Hash)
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

	if _, err := r.Commit(t.Context(), "does-not-exist"); !errors.Is(err, ErrResolve) {
		t.Errorf("Commit(unknown) error = %v, want ErrResolve", err)
	}
}

func TestHeadRef(t *testing.T) {
	fs := memfs.New()
	b := git_util.Branched(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Branched: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	ref, err := r.HeadRef(t.Context())
	if err != nil {
		t.Fatalf("HeadRef: %v", err)
	}
	want := Ref{Name: "feature/widget", Full: "refs/heads/feature/widget", Kind: RefBranch, Hash: b.Head().String()}
	if ref != want {
		t.Errorf("HeadRef = %+v, want %+v", ref, want)
	}
}

// TestHeadRefDetached checks a detached HEAD is the commit it is at.
func TestHeadRefDetached(t *testing.T) {
	fs := memfs.New()
	b := git_util.Branched(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Branched: %v", err)
	}
	head := b.Head()
	if err := b.Repository().Storer.SetReference(plumbing.NewHashReference(plumbing.HEAD, head)); err != nil {
		t.Fatal(err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	ref, err := r.HeadRef(t.Context())
	if want := CommitRef(head.String()); err != nil || ref != want {
		t.Errorf("HeadRef = %+v, %v; want %+v", ref, err, want)
	}
}

func TestHeadRefEmptyRepo(t *testing.T) {
	fs := memfs.New()
	if err := git_util.InitEmptyRepo(fs, "repo"); err != nil {
		t.Fatalf("InitEmptyRepo: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if ref, err := r.HeadRef(t.Context()); !errors.Is(err, ErrNoHead) {
		t.Errorf("HeadRef on an empty repo = %+v, %v; want ErrNoHead", ref, err)
	}
}

// TestBranchAndTagWithSameName checks that a branch and a tag sharing a short
// name stay distinguishable through Full, and that each resolves to its own
// commit.
func TestBranchAndTagWithSameName(t *testing.T) {
	fs := memfs.New()
	b := git_util.NewBareRepo(fs, "repo").
		Write("f.txt", "1\n").
		Commit("tagged commit").
		Tag("same")
	def := b.DefaultBranch()
	b.Branch("same").
		Write("f.txt", "2\n").
		Commit("branch commit").
		Checkout(def)
	if err := b.Err(); err != nil {
		t.Fatalf("build: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	branches, err := r.Branches(t.Context())
	if err != nil {
		t.Fatalf("Branches: %v", err)
	}
	tags, err := r.Tags(t.Context())
	if err != nil {
		t.Fatalf("Tags: %v", err)
	}
	branch, tag := findRef(branches, "same"), findRef(tags, "same")
	if branch == nil || tag == nil {
		t.Fatalf("missing branch or tag named same: %v %v", branches, tags)
	}
	if branch.Full != "refs/heads/same" || tag.Full != "refs/tags/same" {
		t.Fatalf("Full names = %q, %q", branch.Full, tag.Full)
	}

	for _, tc := range []struct {
		ref  *Ref
		want string
	}{{branch, "branch commit"}, {tag, "tagged commit"}} {
		c, err := r.Commit(t.Context(), tc.ref.Full)
		if err != nil {
			t.Fatalf("Commit(%s): %v", tc.ref.Full, err)
		}
		if c.Subject != tc.want {
			t.Errorf("Commit(%s).Subject = %q, want %q", tc.ref.Full, c.Subject, tc.want)
		}
	}
}

// TestTagsSkipNonCommitTargets checks that a tag pointing at a tree is left
// out instead of failing the whole listing, and that a tag of an annotated
// tag is peeled through both tag objects.
func TestTagsSkipNonCommitTargets(t *testing.T) {
	fs := memfs.New()
	b := git_util.Tagged(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Tagged: %v", err)
	}
	gr := b.Repository()
	head, err := gr.CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if err := gr.Storer.SetReference(plumbing.NewHashReference("refs/tags/a-tree", head.TreeHash)); err != nil {
		t.Fatalf("tag a tree: %v", err)
	}
	inner, err := gr.Reference("refs/tags/v0.2.0", false)
	if err != nil {
		t.Fatalf("Reference(v0.2.0): %v", err)
	}
	if _, err := gr.CreateTag("nested", inner.Hash(), &gogit.CreateTagOptions{
		Tagger:  &object.Signature{Name: "T", Email: "t@example.com", When: head.Committer.When},
		Message: "tag of a tag\n",
	}); err != nil {
		t.Fatalf("CreateTag(nested): %v", err)
	}

	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	tags, err := r.Tags(t.Context())
	if err != nil {
		t.Fatalf("Tags: %v (one non-commit tag must not fail the list)", err)
	}
	if findRef(tags, "a-tree") != nil {
		t.Error("Tags() lists a tag that points at a tree")
	}
	nested := findRef(tags, "nested")
	if nested == nil {
		t.Fatalf("Tags() missing nested; got %v", tags)
	}
	if nested.Hash != head.Hash.String() {
		t.Errorf("nested tag Hash = %s, want commit %s", nested.Hash, head.Hash)
	}
}

func findRef(refs []Ref, name string) *Ref {
	for i := range refs {
		if refs[i].Name == name {
			return &refs[i]
		}
	}
	return nil
}

// TestRefNamed checks a branch or tag found by its full name is as Branches
// and Tags list it, and that nothing else is found: a tag of a tree, HEAD,
// a name git would not take, or none.
func TestRefNamed(t *testing.T) {
	fs := memfs.New()
	b := git_util.Tagged(fs, "repo")
	if err := b.Err(); err != nil {
		t.Fatalf("Tagged: %v", err)
	}
	gr := b.Repository()
	head, err := gr.CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if err := gr.Storer.SetReference(plumbing.NewHashReference("refs/tags/a-tree", head.TreeHash)); err != nil {
		t.Fatalf("tag a tree: %v", err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	branches, err := r.Branches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	tags, err := r.Tags(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range append(branches, tags...) {
		if got, err := r.RefNamed(t.Context(), want.Full); err != nil || got != want {
			t.Errorf("RefNamed(%s) = %+v, %v; want %+v", want.Full, got, err, want)
		}
	}
	for _, full := range []string{"refs/tags/a-tree", "HEAD", "refs/heads/nope", "refs/heads/../../config", "main", ""} {
		if got, err := r.RefNamed(t.Context(), full); !errors.Is(err, ErrResolve) {
			t.Errorf("RefNamed(%q) = %+v, %v; want ErrResolve", full, got, err)
		}
	}
}
