// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"time"

	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing/object"

	"github.com/onee-only/sshtash/internal/relpath"
	"github.com/onee-only/sshtash/internal/slots"
)

// BlameHunk is a run of consecutive lines of a file last changed by the same
// commit.
type BlameHunk struct {
	// Start is the hunk's first line (0-based) and Count how many lines it
	// spans.
	Start, Count int
	// Commit is the hash of the commit that last changed the lines.
	Commit string
	// Author is that commit's author name, and When its author date.
	Author string
	When   time.Time
}

// blameCacheSize is how many blames a Repository keeps. A blame at a commit
// never changes, so going back to a file is free while it is cached.
const blameCacheSize = 16

// Blame reports, for the file at path in revision rev, which commit last
// changed each line, as hunks in line order. It returns ErrResolve if rev
// does not name a commit and ErrPathNotFound if the revision has no file at
// path. Renames are not followed: lines are attributed to the commit that
// gave the file its current name, as git blame does by default.
//
// ctx is honoured while the blame waits for its turn to run; once running, it
// finishes (its result is cached, so asking again is free): go-git's Blame
// takes no context, and the line diff it runs for every commit it walks
// (utils/diff.Do) can be neither cancelled nor bounded in time.
func (r *Repository) Blame(ctx context.Context, rev, path string) ([]BlameHunk, error) {
	c, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	path = relpath.Clean(path)
	key := c.Hash.String() + "\x00" + path
	if h, ok := r.blames.get(key); ok {
		return h, nil
	}

	release, err := slots.Work().Acquire(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	h, err := blame(c, path)
	if err != nil {
		return nil, err
	}
	r.blames.put(key, h)
	return h, nil
}

// blame runs go-git's blame and groups its lines into hunks.
func blame(c *object.Commit, path string) ([]BlameHunk, error) {
	if _, err := c.File(path); err != nil {
		return nil, errors.Join(ErrPathNotFound, err)
	}
	res, err := gogit.Blame(c, path)
	if err != nil {
		return nil, err
	}
	var hunks []BlameHunk
	for i, l := range res.Lines {
		hash := l.Hash.String()
		if n := len(hunks); n > 0 && hunks[n-1].Commit == hash {
			hunks[n-1].Count++
			continue
		}
		hunks = append(hunks, BlameHunk{Start: i, Count: 1, Commit: hash, Author: l.AuthorName, When: l.Date})
	}
	return hunks, nil
}
