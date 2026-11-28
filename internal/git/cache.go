// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"runtime"
	"sync"
)

// workSlots bounds how many blames and diffs run at once in the process.
// go-git cannot stop either once it is computing (see Blame and FileDiff), so
// a burst of them (many sessions, or one user flicking through files) would
// otherwise take every CPU.
var workSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// packSlots bounds how many fetches and pushes are served at once (see
// UploadPack and ReceivePack). They have slots of their own: a fetch holds one for as long as the client takes
// to receive its pack, which must not hold back the blames and diffs the
// screens wait on.
var packSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// acquireWork waits for a work slot, giving up when ctx is done. The caller
// calls release when it is finished.
func acquireWork(ctx context.Context) (release func(), err error) {
	return acquire(ctx, workSlots)
}

// acquire waits for one of slots, giving up when ctx is done. The caller
// calls release when it is finished.
func acquire(ctx context.Context, slots chan struct{}) (release func(), err error) {
	select {
	case slots <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-slots
		return nil, err
	}
	return func() { <-slots }, nil
}

// lru is a small least-recently-used cache of finished results, for work
// whose result never changes (a blame or a diff at a commit). It is safe for
// concurrent use; the zero value is not usable (see newLRU).
type lru[V any] struct {
	mu      sync.Mutex
	size    int
	entries map[string]V
	order   []string // keys, least recently used first
}

func newLRU[V any](size int) *lru[V] {
	return &lru[V]{size: size, entries: make(map[string]V)}
}

func (c *lru[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	v, ok := c.entries[key]
	if ok {
		c.touch(key)
	}
	return v, ok
}

func (c *lru[V]) put(key string, v V) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		c.touch(key)
		return
	}
	if len(c.order) == c.size {
		delete(c.entries, c.order[0])
		c.order = c.order[1:]
	}
	c.entries[key] = v
	c.order = append(c.order, key)
}

// touch marks key most recently used. The caller holds mu.
func (c *lru[V]) touch(key string) {
	for i, k := range c.order {
		if k == key {
			c.order = append(append(c.order[:i:i], c.order[i+1:]...), key)
			return
		}
	}
}
