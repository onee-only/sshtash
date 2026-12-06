// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import "sync"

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
