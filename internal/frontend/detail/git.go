// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"github.com/go-git/go-git/v6/plumbing"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// Git is the read-only view of a single repository the detail screen needs. It
// is satisfied by *git.Repository; the interface keeps the screen testable with
// a fake and free of any direct dependency on how repositories are opened.
//
// Every revision the screen passes in is either a full ref name (to resolve a
// selection once) or a commit hash (everything after that), never a short
// name, so a branch and a tag sharing a name cannot be confused.
type Git interface {
	// HeadRef is the branch HEAD points at, or git.ErrNoHead when that
	// branch does not exist. It seeds the default revision.
	HeadRef() (*plumbing.Reference, error)
	// Branches and Tags list the selectable revisions for the ref picker.
	Branches() ([]git.Ref, error)
	Tags() ([]git.Ref, error)
	// Commit resolves a revision to its commit (for the control row, and to
	// pin a selected ref to a commit hash).
	Commit(rev string) (*git.Commit, error)
	// ResolveCommit expands a commit hash prefix typed in the ref picker;
	// it never reads the input as a ref name.
	ResolveCommit(prefix string) (*git.Commit, error)
	// Tree lists directory entries at a revision (the Code tab).
	Tree(rev, dir string) ([]git.TreeEntry, error)
	// Blob reads a blob by the hash a Tree entry carries, up to maxSize
	// bytes (the README source).
	Blob(hash string, maxSize int64) ([]byte, error)
	// Log starts a walk of a revision's history, newest first (the History
	// tab's pages).
	Log(rev string) (*git.LogIter, error)
}

// Opener opens the Git reader for a catalogued repository. It is injected by the
// transport layer, which knows where repositories live (an in-memory fixture
// filesystem today, a real repository root later). The detail screen calls it
// from a tea.Cmd, off the UI goroutine, so it may do blocking I/O.
type Opener func(repo metadata.Repo) (Git, error)
