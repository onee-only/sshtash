// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"container/list"
	"context"
	"path"
	"strings"
	"sync"

	"github.com/go-git/go-billy/v6"
)

// DefaultPoolSize is how many repositories a Pool keeps open unless told
// otherwise.
const DefaultPoolSize = 32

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
	fs   billy.Filesystem
	size int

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

// pathLock is the lock of a path, and how many hold it or wait for it.
type pathLock struct {
	slot chan struct{}
	n    int
}

// NewPool is a Pool over the repositories in fs, keeping size of them open
// (DefaultPoolSize if not positive).
func NewPool(fs billy.Filesystem, size int) *Pool {
	if size <= 0 {
		size = DefaultPoolSize
	}
	return &Pool{
		fs:    fs,
		size:  size,
		open:  map[string]*list.Element{},
		order: list.New(),
		kin:   map[string]*kin{},
		locks: map[string]*pathLock{},
	}
}

// FS is the filesystem the pool's repositories are in.
func (p *Pool) FS() billy.Filesystem { return p.fs }

// Open is the handle to the repository at rel (as for Open), opening it if
// it is not open already: while it is, others are opened and found. A
// repository that fails to open is not kept.
func (p *Pool) Open(rel string) (*Repository, error) {
	key := poolKey(rel)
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

	r, err := open(p.fs, rel, k)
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
	for p.order.Len() > p.size {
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
	key := poolKey(rel)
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
	key := poolKey(rel)
	p.mu.Lock()
	l := p.locks[key]
	if l == nil {
		l = &pathLock{slot: make(chan struct{}, 1)}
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
	release, err := acquire(ctx, l.slot)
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
	if l := p.locks[poolKey(rel)]; l != nil {
		return l.n
	}
	return 0
}

// poolKey is the key rel is kept under: the same for every way of writing
// the same path.
func poolKey(rel string) string {
	return strings.TrimPrefix(path.Clean("/"+rel), "/")
}
