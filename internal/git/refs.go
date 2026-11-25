// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"fmt"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// ErrResolve is returned when a revision cannot be resolved to a commit (an
// unknown branch/tag/hash, or a ref that does not peel to a commit).
var ErrResolve = errors.New("git: cannot resolve revision")

// ErrNoHead is returned by HeadRef when HEAD names a branch that does not
// exist, as in an empty repository.
var ErrNoHead = errors.New("git: HEAD does not point at a commit")

// RefKind distinguishes a branch from a tag in a Ref.
type RefKind int

const (
	// RefBranch is a branch reference (refs/heads/*).
	RefBranch RefKind = iota
	// RefTag is a tag reference (refs/tags/*), lightweight or annotated.
	RefTag
	// RefCommit is a single commit picked by hash rather than through a
	// branch or tag. Branches and Tags never return it; see CommitRef.
	RefCommit
)

// Ref is a named reference the UI can offer for selection: a branch or a tag,
// together with the commit it ultimately points at. For annotated tags Hash is
// the target commit, not the tag object, so callers always get a commit.
type Ref struct {
	// Name is the short reference name for display, e.g. "main",
	// "feature/x", "v0.1.0". It is ambiguous on its own (a branch and a tag
	// may share it); use Full to identify or resolve the ref.
	Name string
	// Full is the unambiguous reference name, e.g. "refs/heads/main" or
	// "refs/tags/v0.1.0", or the full commit hash for a RefCommit. It is
	// what should be passed to Commit to resolve the ref.
	Full string
	// Kind is whether this is a branch, a tag or a single commit.
	Kind RefKind
	// Hash is the hash of the commit the ref resolved to when listed.
	Hash string
}

// HeadRef returns HEAD as go-git resolves it: the branch reference HEAD
// points at (named refs/heads/...). HEAD is never detached, since only this
// program writes to the repositories. The hash is not peeled or checked;
// resolve it with Commit. It
// returns ErrNoHead when HEAD names a branch that does not exist, which is the
// normal state of a repository nothing has been pushed to yet; any other error
// means the repository could not be read.
func (r *Repository) HeadRef() (*plumbing.Reference, error) {
	head, err := r.repo.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil, errors.Join(ErrNoHead, err)
	}
	if err != nil {
		return nil, err
	}
	return head, nil
}

// Branches returns the repository's branches, sorted by name. The result is
// empty (not an error) for a repository that has no branches yet.
func (r *Repository) Branches() ([]Ref, error) {
	iter, err := r.repo.Branches()
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var refs []Ref
	if err := iter.ForEach(func(ref *plumbing.Reference) error {
		refs = append(refs, Ref{
			Name: ref.Name().Short(),
			Full: ref.Name().String(),
			Kind: RefBranch,
			Hash: ref.Hash().String(),
		})
		return nil
	}); err != nil {
		return nil, err
	}

	sortRefs(refs)
	return refs, nil
}

// Tags returns the repository's tags, sorted by name. Both lightweight and
// annotated tags are included; each Hash is peeled to the target commit so an
// annotated tag reports its commit rather than the tag object. Tags that do
// not lead to a commit (git allows tagging a tree or a blob) are left out,
// since there is no revision to browse.
func (r *Repository) Tags() ([]Ref, error) {
	iter, err := r.repo.Tags()
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var refs []Ref
	if err := iter.ForEach(func(ref *plumbing.Reference) error {
		// A tag that does not peel to a commit is skipped rather than
		// failing the whole list.
		if hash, err := r.peel(ref.Hash()); err == nil {
			refs = append(refs, Ref{
				Name: ref.Name().Short(),
				Full: ref.Name().String(),
				Kind: RefTag,
				Hash: hash.String(),
			})
		}
		return nil
	}); err != nil {
		return nil, err
	}

	sortRefs(refs)
	return refs, nil
}

// Commit resolves a revision (a branch or tag name, HEAD, a full or short
// hash, or any git revision expression) to its commit. Annotated tags are
// peeled to the commit they point at. It returns ErrResolve if the revision
// does not name a commit.
func (r *Repository) Commit(rev string) (*Commit, error) {
	c, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	return commitFrom(c), nil
}

// commitObject resolves a revision to its underlying go-git commit object. It
// is the shared resolution path for Commit and the tree/blob/log readers,
// peeling annotated tags to the commit they point at. It returns ErrResolve
// (wrapped) when the revision does not name a commit.
func (r *Repository) commitObject(rev string) (*object.Commit, error) {
	hash, err := r.repo.ResolveRevision(plumbing.Revision(rev))
	if err != nil {
		return nil, errors.Join(ErrResolve, err)
	}
	peeled, err := r.peel(*hash)
	if err != nil {
		return nil, errors.Join(ErrResolve, err)
	}
	c, err := r.repo.CommitObject(peeled)
	if err != nil {
		return nil, errors.Join(ErrResolve, err)
	}
	return c, nil
}

// maxPeelDepth bounds how many tag objects peel follows, so a malformed chain
// of tags cannot loop forever.
const maxPeelDepth = 16

// peel resolves hash to the commit it ultimately points at. A ref that already
// points at a commit is returned unchanged; annotated tags (including tags of
// tags) are followed through to their target commit. It fails if the chain
// ends at something other than a commit.
func (r *Repository) peel(hash plumbing.Hash) (plumbing.Hash, error) {
	for range maxPeelDepth {
		if _, err := r.repo.CommitObject(hash); err == nil {
			return hash, nil
		}
		tag, err := r.repo.TagObject(hash)
		if err != nil {
			return plumbing.ZeroHash, err
		}
		if tag.TargetType != plumbing.CommitObject && tag.TargetType != plumbing.TagObject {
			return plumbing.ZeroHash, fmt.Errorf("tag %s points at a %s, not a commit", tag.Name, tag.TargetType)
		}
		hash = tag.Target
	}
	return plumbing.ZeroHash, fmt.Errorf("tag chain at %s is deeper than %d", hash, maxPeelDepth)
}

// sortRefs orders refs lexicographically by name so listings are stable.
func sortRefs(refs []Ref) {
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
}
