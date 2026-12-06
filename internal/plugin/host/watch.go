// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package host

import (
	"context"
	"sync"

	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// watcher calls a plugin's Changed hook, one repository at a time, for the
// repositories it was told of: each once, however often it was told of it
// before its call began, with what each time said together, in the order
// they were first told.
type watcher struct {
	p    *running
	hook func(ctx context.Context, id metadata.RepoID, what repos.Changes)

	mu      sync.Mutex
	pending map[metadata.RepoID]repos.Changes
	order   []metadata.RepoID
	busy    bool          // something is pending, or being called
	idle    chan struct{} // closed while not busy
	wake    chan struct{}
}

func newWatcher(p *running, hook func(context.Context, metadata.RepoID, repos.Changes)) *watcher {
	idle := make(chan struct{})
	close(idle)
	return &watcher{p: p, hook: hook, pending: map[metadata.RepoID]repos.Changes{}, idle: idle, wake: make(chan struct{}, 1)}
}

// add has the hook called for id, of what changed. It does not wait.
func (w *watcher) add(id metadata.RepoID, what repos.Changes) {
	w.mu.Lock()
	if was, ok := w.pending[id]; ok {
		w.pending[id] = was | what
	} else {
		if !w.busy {
			w.busy, w.idle = true, make(chan struct{})
		}
		w.pending[id] = what
		w.order = append(w.order, id)
	}
	w.mu.Unlock()
	select {
	case w.wake <- struct{}{}:
	default:
	}
}

// run calls the hook for what is added, until ctx is done.
func (w *watcher) run(ctx context.Context) error {
	for {
		select {
		case <-ctx.Done():
			return nil
		case <-w.wake:
		}
		for ctx.Err() == nil {
			w.mu.Lock()
			if len(w.order) == 0 {
				if w.busy {
					w.busy = false
					close(w.idle)
				}
				w.mu.Unlock()
				break
			}
			id := w.order[0]
			w.order = w.order[1:]
			what := w.pending[id]
			delete(w.pending, id)
			w.mu.Unlock()
			w.p.recovered("Changed", func() { w.hook(ctx, id, what) })
		}
	}
}

// wait returns once nothing is pending, or ctx is done.
func (w *watcher) wait(ctx context.Context) error {
	w.mu.Lock()
	idle := w.idle
	w.mu.Unlock()
	select {
	case <-idle:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}
