// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// Git is the read-only view of a single repository the detail screen needs. It
// is satisfied by *git.Repository; the interface keeps the screen testable with
// a fake and free of any direct dependency on how repositories are opened.
type Git interface {
	// HeadRef is the short name of the branch HEAD points at, or "" when HEAD
	// is detached or unborn. It seeds the default revision.
	HeadRef() string
	// Branches and Tags list the selectable revisions for the ref picker.
	Branches() ([]git.Ref, error)
	Tags() ([]git.Ref, error)
	// Commit resolves a revision to its commit (for the control row).
	Commit(rev string) (*git.Commit, error)
	// Tree lists directory entries at a revision (the Code tab).
	Tree(rev, dir string) ([]git.TreeEntry, error)
	// Blob reads a file's content at a revision (the README source).
	Blob(rev, file string) ([]byte, error)
	// Log returns history most-recent-first (the History tab).
	Log(rev string, limit int) ([]git.Commit, error)
}

// Opener opens the Git reader for a catalogued repository. It is injected by the
// transport layer, which knows where repositories live (an in-memory fixture
// filesystem today, a real repository root later). It runs inside a tea.Cmd, so
// it may do blocking I/O.
type Opener func(repo metadata.Repo) (Git, error)
