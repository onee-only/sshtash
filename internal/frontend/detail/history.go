// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"slices"
	"sync"

	"github.com/onee-only/sshtash/internal/git"
)

// historyCacheLimit caps how many commits a historyPager keeps. Pages within
// the cached range are served from memory; pages beyond it are read by a
// fresh walk that skips to them, so memory stays bounded however far the user
// pages.
const historyCacheLimit = 5000

// historyPager serves History tab pages for one pinned revision. It keeps a
// single Log walk open and caches every commit read so far, so paging forward
// reads only the new page and paging back reads nothing, while the walk's full
// state keeps merge histories exact.
//
// Page loads run in tea.Cmds, so two may overlap (the user pages twice
// quickly); the mutex serialises them over the shared walk.
type historyPager struct {
	git   Git
	rev   string
	limit int // historyCacheLimit; overridable in tests

	mu      sync.Mutex
	walk    *git.LogIter // nil before the first read and once finished
	done    bool         // the walk reached the end of the history
	commits []git.Commit // every commit read so far, in walk order
}

func newHistoryPager(g Git, rev string) *historyPager {
	return &historyPager{git: g, rev: rev, limit: historyCacheLimit}
}

// page returns page index p (0-based) of size commits, and whether more
// commits follow it.
func (h *historyPager) page(p, size int) (commits []git.Commit, hasNext bool, err error) {
	h.mu.Lock()
	defer h.mu.Unlock()

	start := p * size
	need := start + size + 1                   // one beyond the page, to learn hasNext
	cached := h.done && start < len(h.commits) // the history ended inside the cache
	if need > h.limit && !cached {
		return h.uncached(start, size)
	}

	if err := h.fill(need); err != nil {
		return nil, false, err
	}
	if start >= len(h.commits) {
		return nil, false, nil
	}
	end := min(start+size, len(h.commits))
	return slices.Clone(h.commits[start:end]), len(h.commits) > end, nil
}

// fill reads from the walk until n commits are cached or the history ends.
// A failed read discards the walk and the cache, so the next call starts over
// cleanly.
func (h *historyPager) fill(n int) error {
	if h.done || len(h.commits) >= n {
		return nil
	}
	if h.walk == nil {
		walk, err := h.git.Log(h.rev)
		if err != nil {
			return err
		}
		h.walk = walk
	}
	want := n - len(h.commits)
	batch, err := h.walk.Next(want)
	if err != nil {
		h.walk.Close()
		h.walk, h.commits = nil, nil
		return err
	}
	h.commits = append(h.commits, batch...)
	if len(batch) < want {
		h.walk, h.done = nil, true
	}
	return nil
}

// uncached reads a page past the cache with a walk of its own, skipping the
// commits before it.
func (h *historyPager) uncached(start, size int) ([]git.Commit, bool, error) {
	walk, err := h.git.Log(h.rev)
	if err != nil {
		return nil, false, err
	}
	defer walk.Close()

	if skipped, err := walk.Skip(start); err != nil || skipped < start {
		return nil, false, err // a nil error here means the page is past the end
	}
	commits, err := walk.Next(size + 1)
	if err != nil {
		return nil, false, err
	}
	if len(commits) > size {
		return commits[:size], true, nil
	}
	return commits, false, nil
}
