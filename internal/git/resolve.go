// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"encoding/hex"
	"errors"
	"fmt"
	"strings"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/plumbing/storer"
)

// MinPrefixLen is the shortest hash prefix ResolveCommit accepts, as in git.
const MinPrefixLen = 4

// ErrBadPrefix is returned by ResolveCommit when its input is not a hex hash
// prefix of MinPrefixLen to 40 digits.
var ErrBadPrefix = errors.New("git: not a commit hash prefix")

// ErrAmbiguous is returned by ResolveCommit when a hash prefix matches more
// than one commit.
var ErrAmbiguous = errors.New("git: ambiguous commit hash prefix")

// CommitRef is the Ref that selects a single commit by hash: its full hash is
// the Full name it resolves by, and its short form the display Name.
func CommitRef(hash string) Ref {
	return Ref{Name: ShortHash(hash), Full: hash, Kind: RefCommit, Hash: hash}
}

// Revisions finds and resolves revisions, as a Repository does.
type Revisions interface {
	RefNamed(ctx context.Context, full string) (Ref, error)
	ResolveCommit(ctx context.Context, prefix string) (*Commit, error)
}

// FindRev is the revision rev names, written as a person would: a branch's
// name, else a tag's (either short, "main", or full, "refs/heads/main"),
// else a commit hash's prefix, in src. It returns ErrResolve if rev names
// none, and ErrAmbiguous if it is a prefix of several commits' hashes.
func FindRev(ctx context.Context, src Revisions, rev string) (Ref, error) {
	for _, prefix := range []string{"refs/heads/", "refs/tags/"} {
		names := []string{prefix + rev}
		if strings.HasPrefix(rev, prefix) {
			names = append(names, rev)
		}
		for _, full := range names {
			ref, err := src.RefNamed(ctx, full)
			if !errors.Is(err, ErrResolve) {
				return ref, err
			}
		}
	}
	c, err := src.ResolveCommit(ctx, rev)
	switch {
	case errors.Is(err, ErrBadPrefix):
		return Ref{}, fmt.Errorf("%w: %q", ErrResolve, rev)
	case err != nil:
		return Ref{}, err
	}
	return CommitRef(c.Hash), nil
}

// ShortHash is the abbreviated form of a commit hash shown to users.
func ShortHash(hash string) string {
	const n = 7
	if len(hash) > n {
		return hash[:n]
	}
	return hash
}

// ResolveCommit expands a hash prefix (MinPrefixLen to 40 hex digits, in any
// case) to the one commit it names. Only commits count: a prefix shared by a
// commit and a tree still names that commit. It returns ErrBadPrefix for
// anything that is not such a prefix, ErrResolve when no commit matches, and
// ErrAmbiguous when several do.
//
// Unlike Commit, it never reads the input as a ref name or a revision
// expression, so a prefix cannot be mistaken for a branch.
func (r *Repository) ResolveCommit(ctx context.Context, prefix string) (*Commit, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	p := strings.ToLower(prefix)
	size := plumbing.ZeroHash.HexSize()
	if len(p) < MinPrefixLen || len(p) > size || !isHex(p) {
		return nil, fmt.Errorf("%w: %q", ErrBadPrefix, prefix)
	}

	if len(p) == size {
		h, _ := plumbing.FromHex(p)
		c, err := r.repo.CommitObject(h)
		if err != nil {
			return nil, errors.Join(ErrResolve, err)
		}
		return commitFrom(c), nil
	}

	hashes, err := r.hashesWithPrefix(ctx, p)
	if err != nil {
		return nil, err
	}
	var found *object.Commit
	for _, h := range hashes {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		c, err := r.repo.CommitObject(h)
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			continue // a tree, blob or tag object
		}
		if err != nil {
			return nil, err
		}
		if found != nil {
			return nil, fmt.Errorf("%w: %s", ErrAmbiguous, p)
		}
		found = c
	}
	if found == nil {
		return nil, fmt.Errorf("%w: no commit starts with %s", ErrResolve, p)
	}
	return commitFrom(found), nil
}

// hashesWithPrefix lists the objects whose hash starts with the lowercase hex
// prefix p. Filesystem storage answers from its pack indexes and loose object
// directories; any other storage is scanned commit by commit.
func (r *Repository) hashesWithPrefix(ctx context.Context, p string) ([]plumbing.Hash, error) {
	// Hashes are matched in whole bytes; an odd final digit is checked on
	// the hex form afterwards.
	whole, err := hex.DecodeString(p[:len(p)&^1])
	if err != nil {
		return nil, fmt.Errorf("%w: %q", ErrBadPrefix, p)
	}

	var candidates []plumbing.Hash
	type prefixLister interface {
		HashesWithPrefix(prefix []byte) ([]plumbing.Hash, error)
	}
	if lister, ok := r.repo.Storer.(prefixLister); ok {
		if candidates, err = lister.HashesWithPrefix(whole); err != nil {
			return nil, err
		}
	} else {
		iter, err := r.repo.Storer.IterEncodedObjects(plumbing.CommitObject)
		if err != nil {
			return nil, err
		}
		err = iter.ForEach(func(o plumbing.EncodedObject) error {
			if err := ctx.Err(); err != nil {
				return err
			}
			if o.Hash().HasPrefix(whole) {
				candidates = append(candidates, o.Hash())
			}
			return nil
		})
		if err != nil && !errors.Is(err, storer.ErrStop) {
			return nil, err
		}
	}

	out := candidates[:0]
	for _, h := range candidates {
		if strings.HasPrefix(h.String(), p) {
			out = append(out, h)
		}
	}
	return out, nil
}

// isHex reports whether s consists only of lowercase hex digits.
func isHex(s string) bool {
	for _, c := range s {
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return false
		}
	}
	return true
}
