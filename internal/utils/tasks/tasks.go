// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package tasks counts what runs until it is to stop: what a
// sync.WaitGroup would, but that one may start as the waiting begins, and
// is then refused.
package tasks

import "sync"

// Group counts the tasks running. Once it is closed none starts, and Done
// is closed as the last running ends. The zero Group is ready.
type Group struct {
	mu      sync.Mutex
	closed  bool
	running int
	done    chan struct{}
}

// Start counts a task in, and reports whether it may run: false once the
// group is closed. One that may calls end as it ends.
func (g *Group) Start() (end func(), ok bool) {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.closed {
		return nil, false
	}
	g.running++
	return sync.OnceFunc(g.end), true
}

func (g *Group) end() {
	g.mu.Lock()
	defer g.mu.Unlock()
	if g.running--; g.running == 0 && g.closed {
		close(g.doneLocked())
	}
}

// Close has no more tasks start, and returns Done.
func (g *Group) Close() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	if !g.closed {
		g.closed = true
		if g.running == 0 {
			close(g.doneLocked())
		}
	}
	return g.doneLocked()
}

// Done is closed once the group is closed and no task runs.
func (g *Group) Done() <-chan struct{} {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.doneLocked()
}

// Running is how many tasks run.
func (g *Group) Running() int {
	g.mu.Lock()
	defer g.mu.Unlock()
	return g.running
}

func (g *Group) doneLocked() chan struct{} {
	if g.done == nil {
		g.done = make(chan struct{})
	}
	return g.done
}
