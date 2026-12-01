// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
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

// HeadRef returns the branch HEAD points at, or the commit, as a RefCommit,
// when HEAD is detached: never in a repository sshtash made, but in one
// brought from elsewhere. The hash is not peeled or checked; resolve the ref
// with Commit. It returns ErrNoHead when HEAD names a
// branch that does not exist, which is the normal state of a repository
// nothing has been pushed to yet; any other error means the repository could
// not be read.
func (r *Repository) HeadRef(ctx context.Context) (Ref, error) {
	if err := ctx.Err(); err != nil {
		return Ref{}, err
	}
	head, err := r.repo.Head()
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return Ref{}, errors.Join(ErrNoHead, err)
	}
	if err != nil {
		return Ref{}, err
	}
	if head.Name() == plumbing.HEAD {
		return CommitRef(head.Hash().String()), nil
	}
	return refOf(head, RefBranch), nil
}

// refOf is the Ref for a go-git reference of kind, with hash as its commit.
func refOf(ref *plumbing.Reference, kind RefKind) Ref {
	return Ref{
		Name: ref.Name().Short(),
		Full: ref.Name().String(),
		Kind: kind,
		Hash: ref.Hash().String(),
	}
}

// Branches returns the repository's branches, sorted by name. The result is
// empty (not an error) for a repository that has no branches yet.
func (r *Repository) Branches(ctx context.Context) ([]Ref, error) {
	iter, err := r.repo.Branches()
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var refs []Ref
	if err := iter.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		refs = append(refs, refOf(ref, RefBranch))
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
func (r *Repository) Tags(ctx context.Context) ([]Ref, error) {
	iter, err := r.repo.Tags()
	if err != nil {
		return nil, err
	}
	defer iter.Close()

	var refs []Ref
	if err := iter.ForEach(func(ref *plumbing.Reference) error {
		if err := ctx.Err(); err != nil {
			return err
		}
		// A tag that does not peel to a commit is skipped rather than
		// failing the whole list.
		if c, err := r.peel(ref.Hash()); err == nil {
			tag := refOf(ref, RefTag)
			tag.Hash = c.Hash.String()
			refs = append(refs, tag)
		}
		return nil
	}); err != nil {
		return nil, err
	}

	sortRefs(refs)
	return refs, nil
}

// RefNamed is the branch or tag whose full name is full, as Branches or
// Tags has it, or ErrResolve if there is none.
func (r *Repository) RefNamed(ctx context.Context, full string) (Ref, error) {
	if err := ctx.Err(); err != nil {
		return Ref{}, err
	}
	name := plumbing.ReferenceName(full)
	kind := RefBranch
	switch {
	case name.Validate() != nil: // nor is it looked for, as a path
		return Ref{}, fmt.Errorf("%w: %q", ErrResolve, full)
	case name.IsTag():
		kind = RefTag
	case !name.IsBranch():
		return Ref{}, fmt.Errorf("%w: %q", ErrResolve, full)
	}
	ref, err := r.repo.Reference(name, false)
	switch {
	case errors.Is(err, plumbing.ErrReferenceNotFound):
		return Ref{}, fmt.Errorf("%w: %q", ErrResolve, full)
	case err != nil:
		return Ref{}, err
	}
	out := refOf(ref, kind)
	if kind == RefTag {
		c, err := r.peel(ref.Hash())
		if err != nil {
			return Ref{}, errors.Join(ErrResolve, err)
		}
		out.Hash = c.Hash.String()
	}
	return out, nil
}

// Commit resolves a revision (a branch or tag name, HEAD, a full or short
// hash, or any git revision expression) to its commit. Annotated tags are
// peeled to the commit they point at. It returns ErrResolve if the revision
// does not name a commit.
func (r *Repository) Commit(ctx context.Context, rev string) (*Commit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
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
	c, err := r.peel(*hash)
	if err != nil {
		return nil, errors.Join(ErrResolve, err)
	}
	return c, nil
}

// maxPeelDepth bounds how many tag objects peel follows, so a malformed chain
// of tags cannot loop forever.
const maxPeelDepth = 16

// peel returns the commit hash ultimately points at: the commit itself, or the
// target of an annotated tag (including tags of tags). It fails if the chain
// ends at something other than a commit.
func (r *Repository) peel(hash plumbing.Hash) (*object.Commit, error) {
	for range maxPeelDepth {
		if c, err := r.repo.CommitObject(hash); err == nil {
			return c, nil
		}
		tag, err := r.repo.TagObject(hash)
		if err != nil {
			return nil, err
		}
		if tag.TargetType != plumbing.CommitObject && tag.TargetType != plumbing.TagObject {
			return nil, fmt.Errorf("tag %s points at a %s, not a commit", tag.Name, tag.TargetType)
		}
		hash = tag.Target
	}
	return nil, fmt.Errorf("tag chain at %s is deeper than %d", hash, maxPeelDepth)
}

// sortRefs orders refs lexicographically by name so listings are stable.
func sortRefs(refs []Ref) {
	sort.Slice(refs, func(i, j int) bool { return refs[i].Name < refs[j].Name })
}
