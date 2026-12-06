// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package browse reads what the detail screen shows from a repository: its
// README, a directory (or the nearest one left when it is gone), and a file
// and what kind it is. It holds the screen's rules for reading, but nothing
// of how the screen draws or when it reads: it knows no Bubble Tea, and every
// call blocks, so the screen runs them in its commands.
package browse

import (
	"context"

	"github.com/onee-only/sshtash/internal/git"
)

// Reader is the part of a repository browse reads through; *git.Repository
// satisfies it.
type Reader interface {
	Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error)
	Blob(ctx context.Context, hash string, maxSize int64) ([]byte, error)
	Log(ctx context.Context, rev string) (*git.LogIter, error)
}
