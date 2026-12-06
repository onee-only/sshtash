// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Git is the read-only view of a single repository the detail screen needs. It
// is satisfied by *git.Repository; the interface keeps the screen testable with
// a fake and free of any direct dependency on how repositories are opened.
//
// Every revision the screen passes in is either a full ref name (to resolve a
// selection once) or a commit hash (everything after that), never a short
// name, so a branch and a tag sharing a name cannot be confused.
//
// Every read takes a context, and gives up once it is done.
type Git interface {
	// HeadRef is the branch HEAD points at, or git.ErrNoHead when that
	// branch does not exist. It seeds the default revision.
	HeadRef(ctx context.Context) (git.Ref, error)
	// Branches and Tags list the selectable revisions for the ref picker.
	Branches(ctx context.Context) ([]git.Ref, error)
	Tags(ctx context.Context) ([]git.Ref, error)
	// RefNamed is the branch or tag of a full name, for a Target's revision.
	RefNamed(ctx context.Context, full string) (git.Ref, error)
	// Commit resolves a revision to its commit (for the control row, and to
	// pin a selected ref to a commit hash).
	Commit(ctx context.Context, rev string) (*git.Commit, error)
	// ResolveCommit expands a commit hash prefix typed in the ref picker;
	// it never reads the input as a ref name.
	ResolveCommit(ctx context.Context, prefix string) (*git.Commit, error)
	// Tree lists directory entries at a revision (the Code tab, the README
	// lookup and the file view).
	Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error)
	// Blob reads a blob by the hash a Tree entry carries, up to maxSize
	// bytes (the README and the file view).
	Blob(ctx context.Context, hash string, maxSize int64) ([]byte, error)
	// Log starts a walk of a revision's history, newest first (the History
	// tab's pages).
	Log(ctx context.Context, rev string) (*git.LogIter, error)
	// Blame reports which commit last changed each line of a file (the
	// file view's blame column). ctx is cancelled when the file is no
	// longer shown.
	Blame(ctx context.Context, rev, path string) ([]git.BlameHunk, error)
	// Compare lists the files changed between two commits (or a commit
	// and its parent), and FileDiff diffs one of them (the diff view). ctx
	// is cancelled when the diff is no longer shown.
	Compare(ctx context.Context, base, head string, mergeBase bool) (git.Comparison, error)
	FileDiff(ctx context.Context, c git.Change, maxSize int64) (git.FileDiff, error)
}

// Opener opens the Git reader for a catalogued repository. It is injected by the
// transport layer, which knows where repositories live (an in-memory fixture
// filesystem today, a real repository root later). The detail screen calls it
// from a tea.Cmd, off the UI goroutine, so it may do blocking I/O.
type Opener func(repo metadata.Repo) (Git, error)
