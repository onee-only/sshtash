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
	"strconv"

	"github.com/onee-only/sshtash/internal/git"
)

// MaxBlobSize caps how large a README or a file is read; a larger one is
// reported (git.ErrTooLarge) instead of being read into memory.
//
// At this size a file's find (find.Hits, in the file view's syncFind) and a
// diff's lines (the diff view's lines) are built on the UI goroutine, as
// they are fast enough there; raising it means moving them into Cmds, as
// highlighting and Markdown rendering already are.
const MaxBlobSize = 1 << 20

// TooLarge says how large is too large to display (MaxBlobSize).
var TooLarge = "over " + strconv.Itoa(MaxBlobSize>>20) + " MiB"

// Reader is the part of a repository browse reads through; *git.Repository
// satisfies it.
type Reader interface {
	Tree(ctx context.Context, rev, dir string) ([]git.TreeEntry, error)
	Blob(ctx context.Context, hash string, maxSize int64) ([]byte, error)
	Log(ctx context.Context, rev string) (*git.LogIter, error)
}
