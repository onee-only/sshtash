// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin

import (
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// The types sshtash shares with plugins: its own, under these names, so a
// plugin uses them without importing sshtash's internals.
type (
	// Repo is a repository as catalogued. Its Path is its RepoID.
	Repo = metadata.Repo
	// RepoID identifies a repository for as long as it exists: its
	// Repo.Path, which a rename does not change. It is what a plugin keys
	// what it keeps of a repository by.
	RepoID = string

	// Ref is a branch or a tag, and the commit it points at.
	Ref = git.Ref
	// RefKind is what a Ref is.
	RefKind = git.RefKind
	// Commit is a commit, as read.
	Commit = git.Commit
	// Signature is a commit's author or committer.
	Signature = git.Signature
	// TreeEntry is an entry of a directory, as listed.
	TreeEntry = git.TreeEntry
	// EntryKind is what a TreeEntry is.
	EntryKind = git.EntryKind
	// LogIter walks a commit's history (see Reader.Log).
	LogIter = git.LogIter
	// RefUpdate is a ref a push changes (see Hooks.PreReceive).
	RefUpdate = git.RefUpdate
)

// The kinds of Ref and of TreeEntry.
const (
	RefBranch = git.RefBranch
	RefTag    = git.RefTag
	RefCommit = git.RefCommit

	EntryFile      = git.EntryFile
	EntryDir       = git.EntryDir
	EntrySymlink   = git.EntrySymlink
	EntrySubmodule = git.EntrySubmodule
)

// The errors sshtash's calls return, to tell with errors.Is.
var (
	// ErrNotFound: no such repository.
	ErrNotFound = metadata.ErrNotFound
	// ErrResolve: a revision that names no commit.
	ErrResolve = git.ErrResolve
	// ErrNoHead: a repository whose HEAD leads to no commit (an empty one).
	ErrNoHead = git.ErrNoHead
	// ErrPathNotFound: no such path at the revision.
	ErrPathNotFound = git.ErrPathNotFound
	// ErrNotBlob: a hash that is no file's.
	ErrNotBlob = git.ErrNotBlob
	// ErrTooLarge: a file over the size asked for.
	ErrTooLarge = git.ErrTooLarge
)
