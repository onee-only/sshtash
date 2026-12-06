// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package git provides the low-level git backend used by sshtash. It wraps
// go-git (v6) over a billy filesystem: billy is the abstraction/injection
// seam, so there is no extra Backend interface. Tests inject a different billy
// filesystem (e.g. a temp-dir osfs) instead of substituting a fake.
//
// The package's job is a single repository's internals: opening one repo
// through a billy filesystem and reading its refs, commits, trees, blobs and
// history. Collection-level concerns (which repositories exist, their names,
// descriptions and ordering) live in internal/storage/metadata.
package git

import (
	"errors"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// ErrOpen is returned by Open when the repository cannot be opened.
var ErrOpen = errors.New("git: cannot open repository")

// Repository is an open handle to a single git repository, the entry point for
// reading its internals.
type Repository struct {
	repo       *gogit.Repository
	storage    lockedRefs       // repo's
	dotgit     billy.Filesystem // where the storage is
	kin        *kin             // the handles of the same repository
	bounds     bounds           // its pool's, or none
	blames     *lru[[]BlameHunk]
	compares   *lru[Comparison]
	mergeBases *lru[plumbing.Hash]
	diffs      *lru[FileDiff]
}

// Commit is a commit, as read.
type Commit struct {
	// Hash is the commit's object hash.
	Hash string
	// Subject is the first line of the commit message.
	Subject string
	// Body is the commit message after the subject, with the blank line that
	// separates them removed. It is empty for single-line messages.
	Body string
	// Committer is who recorded the commit and when; its When is the
	// commit's timestamp as shown in listings.
	Committer Signature
}

// Signature is who made a commit and when.
type Signature struct {
	Name  string
	Email string
	When  time.Time
}

// Open opens the git repository at the billy-relative path rel inside fsys,
// as a handle of its own, its work unbounded: see Pool for one shared by
// everyone who opens the repository.
// Whether rel is bare (no working tree) is detected from its layout, so the
// caller only needs to supply a path.
//
// For non-bare repos the .git directory holds the storage and rel is the
// worktree; for bare repos rel itself holds the storage and there is no
// worktree.
func Open(fsys billy.Filesystem, rel string) (*Repository, error) {
	return open(fsys, rel, new(kin), bounds{})
}

// open opens the repository at rel as Open does, as one of k, within b.
func open(fsys billy.Filesystem, rel string, k *kin, b bounds) (*Repository, error) {
	worktree, err := fsys.Chroot(rel)
	if err != nil {
		return nil, errors.Join(ErrOpen, err)
	}

	bare := isBare(worktree)

	dotgit := worktree
	if !bare {
		dotgit, err = worktree.Chroot(gogit.GitDirName)
		if err != nil {
			return nil, errors.Join(ErrOpen, err)
		}
		worktree = nil
	}

	storer := lockedRefs{Storage: newStorage(dotgit, objectCacheSize), mu: &k.refs, seen: &packsSeen{}}
	gr, err := gogit.Open(storer, worktree)
	if err != nil {
		return nil, errors.Join(ErrOpen, err)
	}
	r := &Repository{
		repo:       gr,
		storage:    storer,
		dotgit:     dotgit,
		kin:        k,
		bounds:     b,
		blames:     newLRU[[]BlameHunk](blameCacheSize),
		compares:   newLRU[Comparison](comparesCacheSize),
		mergeBases: newLRU[plumbing.Hash](mergeBasesCacheSize),
		diffs:      newWeightedLRU(diffCacheBytes, FileDiff.size),
	}
	k.add(r)
	return r, nil
}

// newStorage is the storage of the repository in dotgit, keeping cacheSize
// of the objects it reads decoded.
func newStorage(dotgit billy.Filesystem, cacheSize cache.FileSize) *filesystem.Storage {
	return filesystem.NewStorageWithOptions(dotgit, cache.NewObjectLRU(cacheSize),
		filesystem.Options{LargeObjectThreshold: largeObjectSize})
}

const (
	// objectCacheSize is how much of the objects it reads a Repository
	// keeps decoded.
	objectCacheSize = 32 * cache.MiByte
	// largeObjectSize is how large an object is read from storage as it is
	// used, rather than into memory whole.
	largeObjectSize = 1 << 20
)

// isBare reports whether the chrooted repository filesystem is a bare repo. A
// working tree exposes a gogit.GitDirName entry; a bare repo instead exposes
// the HEAD/objects/refs markers at its top level.
func isBare(repoFS billy.Filesystem) bool {
	if _, err := repoFS.Stat(gogit.GitDirName); err == nil {
		return false
	}
	for _, p := range []string{"HEAD", "objects", "refs"} {
		if _, err := repoFS.Stat(p); err != nil {
			return false
		}
	}
	return true
}

// Head returns the HEAD commit, or nil if the repository has no commits or
// HEAD cannot be resolved (both are non-fatal for a freshly initialised repo).
func (r *Repository) Head() *Commit {
	ref, err := r.repo.Head()
	if err != nil {
		return nil
	}
	c, err := r.repo.CommitObject(ref.Hash())
	if err != nil {
		return nil
	}
	return commitFrom(c)
}

// commitFrom converts a go-git commit object into the exported Commit subset.
func commitFrom(c *object.Commit) *Commit {
	return &Commit{
		Hash:      c.Hash.String(),
		Subject:   subject(c.Message),
		Body:      body(c.Message),
		Committer: Signature{Name: c.Committer.Name, Email: c.Committer.Email, When: c.Committer.When},
	}
}

// subject returns the first line of a commit message, without a trailing
// carriage return from CRLF line endings.
func subject(msg string) string {
	first, _, _ := strings.Cut(msg, "\n")
	return strings.TrimSuffix(first, "\r")
}

// body returns the commit message after its first line, with surrounding blank
// lines trimmed. It is empty for single-line messages.
func body(msg string) string {
	_, rest, _ := strings.Cut(msg, "\n")
	return strings.TrimSpace(rest)
}
