// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package history

import (
	"context"
	"errors"
	"slices"
	"sync"
	"sync/atomic"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
)

// pagerCacheLimit caps how many commits a pager keeps, so memory stays
// bounded however far the user pages.
const pagerCacheLimit = 5000

// errClosed is a pager's error once it has been closed.
var errClosed = errors.New("history: pager closed")

// pager serves the pages of one revision's history. It keeps one
// Log walk open and a window of the commits it read last, up to limit of
// them: paging forward reads only the new page, from where the walk stands,
// and paging back within the window reads nothing. The walk's full state keeps
// merge histories exact.
//
// Paging back past the window walks again, to a window that ends at the page
// asked for (commits before it would only be dropped), so the pages before
// it are again served from memory.
//
// Pages may be asked for concurrently (the user pages twice quickly); they
// are served one at a time over the shared walk.
type pager struct {
	git   browse.Reader
	rev   string
	limit int // pagerCacheLimit; overridable in tests

	closed atomic.Bool
	mu     sync.Mutex
	walk   *git.LogIter // stands just after the window; nil before the first read and at the end
	done   bool         // the walk reached the end: the window ends with the history
	start  int          // the history index of window[0]
	window []git.Commit
}

// newPager pages the history of rev, best a commit hash so that it cannot
// move between pages.
func newPager(r browse.Reader, rev string) *pager {
	return &pager{git: r, rev: rev, limit: pagerCacheLimit}
}

// Rev is the revision whose history h pages.
func (h *pager) Rev() string { return h.rev }

// Page returns page index p (0-based) of size commits, and whether more
// commits follow it. It returns errClosed once h is closed.
func (h *pager) Page(ctx context.Context, p, size int) (commits []git.Commit, hasNext bool, err error) {
	h.mu.Lock()
	defer h.unlock()
	if h.closed.Load() {
		return nil, false, errClosed
	}

	start := p * size
	need := start + size + 1     // one beyond the page, to learn hasNext
	keep := max(h.limit, size+1) // the window must hold a page and one more
	if start < h.start {
		h.restart()
	}
	if err := h.readTo(ctx, need, keep); err != nil {
		return nil, false, err
	}
	end := h.start + len(h.window)
	if start >= end {
		return nil, false, nil
	}
	page := h.window[start-h.start : min(start+size, end)-h.start]
	return slices.Clone(page), end > start+size, nil
}

// Close releases the walk h keeps open. It does not wait: a page still being
// read closes the walk when it is done.
func (h *pager) Close() {
	h.closed.Store(true)
	if h.mu.TryLock() {
		h.unlock()
	}
}

// unlock releases h, first dropping the walk if h has been closed.
func (h *pager) unlock() {
	if h.closed.Load() {
		h.restart()
	}
	h.mu.Unlock()
}

// restart drops the window and the walk, so the next read walks from the
// start of the history again. It also discards a walk after a failed read.
func (h *pager) restart() {
	if h.walk != nil {
		h.walk.Close()
	}
	h.walk, h.done, h.start, h.window = nil, false, 0, nil
}

// readTo extends the window until it reaches history index need (exclusive)
// or the history ends, keeping at most keep commits. Commits that would only
// be dropped again are skipped rather than read.
func (h *pager) readTo(ctx context.Context, need, keep int) error {
	pos := h.start + len(h.window) // where the walk stands
	if h.done || pos >= need {
		return nil
	}
	if h.walk == nil { // a fresh walk, with an empty window
		walk, err := h.git.Log(ctx, h.rev)
		if err != nil {
			return err
		}
		h.walk = walk
	}
	if from := need - keep; from > pos {
		skipped, err := h.walk.Skip(ctx, from-pos)
		if err != nil {
			h.restart()
			return err
		}
		h.start, h.window = pos+skipped, nil
		if pos += skipped; pos < from {
			h.finish()
			return nil
		}
	}
	batch, err := h.walk.Next(ctx, need-pos)
	if err != nil {
		h.restart()
		return err
	}
	h.window = append(h.window, batch...)
	if len(batch) < need-pos {
		h.finish()
	}
	if over := len(h.window) - keep; over > 0 {
		h.window = slices.Clone(h.window[over:])
		h.start += over
	}
	return nil
}

// finish records that the walk reached the end of the history.
func (h *pager) finish() {
	h.walk, h.done = nil, true
}
