// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"io"

	"github.com/go-git/go-git/v6/plumbing/object"
)

// LogIter walks the commits reachable from one revision, newest first. Read
// it in batches with Next, or move past commits with Skip.
//
// Commits are ordered by committer time, the way git log orders them by
// default: the walk always yields a commit before its parents, and among the
// commits it can yield next it takes the most recent. The iterator keeps the
// walk's whole state (the commits waiting to be visited and those already
// seen), so a history read a little at a time comes out exactly as one read
// in a single pass, merged side branches included, and resuming costs only
// the commits read next.
//
// Every read takes the context of its own caller, since a walk outlives the
// request that started it. A LogIter is not safe for concurrent use.
type LogIter struct {
	iter object.CommitIter
	done bool
}

// Log starts a walk of the history reachable from rev. It returns ErrResolve
// if rev does not name a commit. Pass a commit hash rather than a branch name
// for a walk that cannot change underneath its reader if the branch moves.
func (r *Repository) Log(ctx context.Context, rev string) (*LogIter, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	commit, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	return &LogIter{iter: object.NewCommitIterCTime(commit, nil, nil)}, nil
}

// Next returns up to n more commits. Fewer than n, with a nil error, means
// the history ended; every later call returns none. After an error, ctx's
// included, the walk cannot be resumed; start a new one.
func (l *LogIter) Next(ctx context.Context, n int) ([]Commit, error) {
	var commits []Commit
	for len(commits) < n {
		c, err := l.advance(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return commits, err
		}
		commits = append(commits, *commitFrom(c))
	}
	return commits, nil
}

// Skip moves past up to n commits without returning them, and reports how
// many it skipped: fewer than n, with a nil error, means the history ended.
// The skipped commits are still walked (their parents decide what comes
// next), but are not converted for the caller. Errors are as for Next.
func (l *LogIter) Skip(ctx context.Context, n int) (int, error) {
	skipped := 0
	for skipped < n {
		_, err := l.advance(ctx)
		if errors.Is(err, io.EOF) {
			break
		}
		if err != nil {
			return skipped, err
		}
		skipped++
	}
	return skipped, nil
}

// advance reads the next commit object, closing the walk when it ends or
// fails, or when ctx is done.
func (l *LogIter) advance(ctx context.Context) (*object.Commit, error) {
	if l.done {
		return nil, io.EOF
	}
	if err := ctx.Err(); err != nil {
		l.Close()
		return nil, err
	}
	c, err := l.iter.Next()
	if err != nil {
		l.Close()
		return nil, err
	}
	return c, nil
}

// Close ends the walk early, releasing its state; afterwards Next and Skip
// return nothing. Closing a finished walk does nothing.
func (l *LogIter) Close() {
	if !l.done {
		l.done = true
		l.iter.Close()
	}
}
