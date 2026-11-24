// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// ErrResolve is returned when a revision cannot be resolved to a commit (an
// unknown branch/tag/hash, or a ref that does not peel to a commit).
var ErrResolve = errors.New("git: cannot resolve revision")

// RefKind distinguishes a branch from a tag in a Ref.
type RefKind int

const (
	// RefBranch is a branch reference (refs/heads/*).
	RefBranch RefKind = iota
	// RefTag is a tag reference (refs/tags/*), lightweight or annotated.
	RefTag
)

// Ref is a named reference the UI can offer for selection: a branch or a tag,
// together with the commit it ultimately points at. For annotated tags Hash is
// the target commit, not the tag object, so callers always get a commit.
type Ref struct {
	// Name is the short reference name, e.g. "main", "feature/x", "v0.1.0".
	Name string
	// Kind is whether this is a branch or a tag.
	Kind RefKind
	// Hash is the hash of the commit the ref resolves to.
	Hash string
}

// HeadRef returns the short name of the branch HEAD points at (e.g. "main"),
// or "" if HEAD is detached, unborn, or cannot be resolved. It gives the UI a
// friendly default revision to show and load.
func (r *Repository) HeadRef() string {
	ref, err := r.repo.Head()
	if err != nil || !ref.Name().IsBranch() {
		return ""
	}
	return ref.Name().Short()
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
// annotated tag reports its commit rather than the tag object.
func (r *Repository) Tags() ([]Ref, error) {
	iter, err := r.repo.Tags()
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var refs []Ref
	if err := iter.ForEach(func(ref *plumbing.Reference) error {
		hash, err := r.peel(ref.Hash())
		if err != nil {
			return err
		}
		refs = append(refs, Ref{
			Name: ref.Name().Short(),
			Kind: RefTag,
			Hash: hash.String(),
		})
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

// peel resolves hash to the commit it ultimately points at. A lightweight tag
// (or any ref) that already points at a commit is returned unchanged; an
// annotated tag is followed through its tag object to the target commit.
func (r *Repository) peel(hash plumbing.Hash) (plumbing.Hash, error) {
	if _, err := r.repo.CommitObject(hash); err == nil {
		return hash, nil
	}
	tag, err := r.repo.TagObject(hash)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	c, err := tag.Commit()
	if err != nil {
		return plumbing.ZeroHash, err
	}
	return c.Hash, nil
}

// sortRefs orders refs lexicographically by name so listings are stable.
func sortRefs(refs []Ref) {
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
}
