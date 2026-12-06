// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"container/list"
	"context"
	"sync"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/utils/relpath"
	"github.com/onee-only/sshtash/internal/utils/slots"
)

// Pool opens the repositories in a filesystem, keeping one handle to each,
// shared by everyone who opens it: what one reads is cached for all. It
// keeps the size most recently opened; a handle it lets go of stays good
// for whoever holds it, and the next to open the repository gets a new one.
// Whatever is pushed to a repository through any of its handles is seen
// through all of them at once, and none reads a ref as another writes it
// (see kin).
//
// The handles' caches are their own: objects are addressed by content, but
// one repository's handle must not find what only another holds.
//
// Pool also serializes the changes to each repository (see Lock). It is
// safe for concurrent use.
type Pool struct {
	fs     billy.Filesystem
	size   int
	bounds bounds

	mu    sync.Mutex
	open  map[string]*list.Element // of *pooled, by path
	order *list.List               // most recently opened first
	kin   map[string]*kin          // by path, of each opened since forgotten
	locks map[string]*pathLock     // by path, of each locked or waited for
}

type pooled struct {
	path string
	repo *Repository
}

// Limits are how much of their work a Pool's repositories do at once,
// each unbounded at 0.
type Limits struct {
	// OpenRepositories is how many repositories are kept open, each with
	// what was read of it cached.
	OpenRepositories int
	// Work is how many blames and diffs are computed at once, Fetches how
	// many fetches are served at once (and files written raw: see
	// Pool.Fetches), and Pushes how many pushes are received at once: each
	// kind waits for slots of its own, the first two with one more kept
	// for the admin (see slots.Reserved).
	Work, Fetches, Pushes int
	// RenameLimit is how many files a diff may add and delete for renames
	// among them to be found by their content, as git's diff.renameLimit.
	RenameLimit int
}

// bounds are what a Pool's repositories share of its Limits: the zero
// bounds are none.
type bounds struct {
	work, fetch, push *slots.Slots
	renameLimit       int
}

// newSlots is n slots and spare kept for the admin, or none (nil) if n is
// 0.
func newSlots(n, spare int) *slots.Slots {
	if n <= 0 {
		return nil
	}
	return slots.New(n, spare)
}

// pathLock is the lock of a path, and how many hold it or wait for it.
type pathLock struct {
	slot *slots.Slots
	n    int
}

// NewPool is a Pool over the repositories in fs, within l.
func NewPool(fs billy.Filesystem, l Limits) *Pool {
	return &Pool{
		fs:   fs,
		size: l.OpenRepositories,
		bounds: bounds{
			work:        newSlots(l.Work, 1),
			fetch:       newSlots(l.Fetches, 1),
			push:        newSlots(l.Pushes, 0),
			renameLimit: l.RenameLimit,
		},
		open:  map[string]*list.Element{},
		order: list.New(),
		kin:   map[string]*kin{},
		locks: map[string]*pathLock{},
	}
}

// FS is the filesystem the pool's repositories are in.
func (p *Pool) FS() billy.Filesystem { return p.fs }

// Fetches are the slots its repositories' fetches wait for, for what else
// is written to a client at its pace: a file as it is, raw.
func (p *Pool) Fetches() *slots.Slots { return p.bounds.fetch }

// Open is the handle to the repository at rel (as for Open), opening it if
// it is not open already: while it is, others are opened and found. A
// repository that fails to open is not kept.
func (p *Pool) Open(rel string) (*Repository, error) {
	key := relpath.Clean(rel)
	p.mu.Lock()
	if e, ok := p.open[key]; ok {
		p.order.MoveToFront(e)
		p.mu.Unlock()
		return e.Value.(*pooled).repo, nil
	}
	k := p.kin[key]
	if k == nil {
		k = new(kin)
		p.kin[key] = k
	}
	p.mu.Unlock()

	r, err := open(p.fs, rel, k, p.bounds)
	if err != nil {
		return nil, err
	}
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.open[key]; ok {
		// Opened meanwhile by another: theirs is the one kept.
		p.order.MoveToFront(e)
		return e.Value.(*pooled).repo, nil
	}
	if p.kin[key] != k {
		return r, nil // forgotten meanwhile: not kept
	}
	p.open[key] = p.order.PushFront(&pooled{path: key, repo: r})
	for p.size > 0 && p.order.Len() > p.size {
		last := p.order.Back()
		p.order.Remove(last)
		delete(p.open, last.Value.(*pooled).path)
	}
	return r, nil
}

// Forget lets go of the handle to the repository at rel, if one is open:
// for a repository whose storage goes. A handle opened after is of another
// repository's (see kin).
func (p *Pool) Forget(rel string) {
	key := relpath.Clean(rel)
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.open[key]; ok {
		p.order.Remove(e)
		delete(p.open, key)
	}
	delete(p.kin, key)
}

// Lock waits until the repository at rel is not being changed, so that it
// may be: pushed to, or removed. It gives up when ctx is done. The caller
// calls unlock when it is finished.
func (p *Pool) Lock(ctx context.Context, rel string) (unlock func(), err error) {
	key := relpath.Clean(rel)
	p.mu.Lock()
	l := p.locks[key]
	if l == nil {
		l = &pathLock{slot: slots.New(1, 0)}
		p.locks[key] = l
	}
	l.n++
	p.mu.Unlock()
	// Kept while it is held or waited for, and no longer.
	done := func() {
		p.mu.Lock()
		defer p.mu.Unlock()
		if l.n--; l.n == 0 {
			delete(p.locks, key)
		}
	}
	release, err := l.slot.Acquire(ctx)
	if err != nil {
		done()
		return nil, err
	}
	return func() { release(); done() }, nil
}

// Waiters is how many hold the lock of the repository at rel or wait for
// it, for a test to wait until an operation it cannot otherwise observe,
// a push over the wire, has reached the lock.
func (p *Pool) Waiters(rel string) int {
	p.mu.Lock()
	defer p.mu.Unlock()
	if l := p.locks[relpath.Clean(rel)]; l != nil {
		return l.n
	}
	return 0
}
