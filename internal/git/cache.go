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

// packSlots bounds how many fetches are served at once (see UploadPack),
// and what else is written to a client at its pace (see AcquireServe).
// They have slots of their own: a fetch holds one for as long as the client
// takes to receive its pack, which must not hold back the blames and diffs
// the screens wait on.
var packSlots = make(chan struct{}, max(1, runtime.GOMAXPROCS(0)/2))

// pushSlots bounds how many pushes are received at once (see ReceivePack):
// slots of their own too, so that the admin's push does not wait for
// anonymous fetches, however many they are.
var pushSlots = make(chan struct{}, 2)

// AcquireServe waits for a slot of the fetches' (see packSlots), for
// writing what a client asks for at the client's pace: a file as it is.
// It gives up when ctx is done. The caller calls release when it is
// finished.
func AcquireServe(ctx context.Context) (release func(), err error) {
	return acquire(ctx, packSlots)
}

// acquireWork waits for a work slot, giving up when ctx is done. The caller
// calls release when it is finished.
func acquireWork(ctx context.Context) (release func(), err error) {
	return acquire(ctx, workSlots)
}

// spareWork and sparePack are a slot each kept for the admin, past
// workSlots and packSlots: however many anonymous fetches and blames are
// under way, the admin's are never all held up behind them.
var (
	spareWork = make(chan struct{}, 1)
	sparePack = make(chan struct{}, 1)
)

// ReservedKey is the context key under which true lets a wait for a slot
// take the one kept for the admin too (see Reserved).
type ReservedKey struct{}

// Reserved is ctx, whose waits for a slot may take the one kept for the
// admin too.
func Reserved(ctx context.Context) context.Context {
	return context.WithValue(ctx, ReservedKey{}, true)
}

// acquire waits for one of slots, or the one kept for the admin if ctx is
// Reserved, giving up when ctx is done. The caller calls release when it
// is finished.
func acquire(ctx context.Context, slots chan struct{}) (release func(), err error) {
	var spare chan struct{} // nil, never ready, unless ctx is Reserved
	if reserved, _ := ctx.Value(ReservedKey{}).(bool); reserved {
		switch slots {
		case workSlots:
			spare = spareWork
		case packSlots:
			spare = sparePack
		}
	}
	var got chan struct{}
	select {
	case slots <- struct{}{}:
		got = slots
	case spare <- struct{}{}:
		got = spare
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-got
		return nil, err
	}
	return func() { <-got }, nil
}

// lru is a small least-recently-used cache of finished results, for work
// whose result never changes (a blame or a diff at a commit). It holds as
// many as fit its budget, each costing what cost says. It is safe for
// concurrent use; the zero value is not usable (see newLRU).
type lru[V any] struct {
	mu      sync.Mutex
	budget  int
	cost    func(V) int
	used    int
	entries map[string]lruEntry[V]
	order   []string // keys, least recently used first
}

type lruEntry[V any] struct {
	v    V
	cost int
}

// newLRU is an lru holding size results.
func newLRU[V any](size int) *lru[V] {
	return newWeightedLRU(size, func(V) int { return 1 })
}

// newWeightedLRU is an lru holding results whose costs add up to budget at
// most. A result costing more than budget is not kept.
func newWeightedLRU[V any](budget int, cost func(V) int) *lru[V] {
	return &lru[V]{budget: budget, cost: cost, entries: make(map[string]lruEntry[V])}
}

func (c *lru[V]) get(key string) (V, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	e, ok := c.entries[key]
	if ok {
		c.touch(key)
	}
	return e.v, ok
}

func (c *lru[V]) put(key string, v V) {
	cost := max(c.cost(v), 1)
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.entries[key]; ok {
		c.touch(key)
		return
	}
	if cost > c.budget {
		return
	}
	for c.used+cost > c.budget {
		oldest := c.order[0]
		c.used -= c.entries[oldest].cost
		delete(c.entries, oldest)
		c.order = c.order[1:]
	}
	c.entries[key] = lruEntry[V]{v, cost}
	c.used += cost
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
