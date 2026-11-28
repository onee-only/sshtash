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
// shared by everyone who opens it: what one reads is cached for all, and
// what is pushed to it through the handle is seen by all at once (a handle
// of its own would not see the packs another wrote). It keeps the size
// most recently opened; a handle it lets go of stays good for whoever holds
// it, and the next to open the repository gets a new one.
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
	locks map[string]chan struct{} // by path; see Lock
}

type pooled struct {
	path string
	repo *Repository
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
		locks: map[string]chan struct{}{},
	}
}

// FS is the filesystem the pool's repositories are in.
func (p *Pool) FS() billy.Filesystem { return p.fs }

// Open is the handle to the repository at rel (as for Open), opening it if
// it is not open already. A repository that fails to open is not kept.
func (p *Pool) Open(rel string) (*Repository, error) {
	key := poolKey(rel)
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.open[key]; ok {
		p.order.MoveToFront(e)
		return e.Value.(*pooled).repo, nil
	}
	r, err := Open(p.fs, rel)
	if err != nil {
		return nil, err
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
// for a repository whose storage goes.
func (p *Pool) Forget(rel string) {
	key := poolKey(rel)
	p.mu.Lock()
	defer p.mu.Unlock()
	if e, ok := p.open[key]; ok {
		p.order.Remove(e)
		delete(p.open, key)
	}
}

// Lock waits until the repository at rel is not being changed, so that it
// may be: pushed to, or removed. It gives up when ctx is done. The caller
// calls unlock when it is finished.
func (p *Pool) Lock(ctx context.Context, rel string) (unlock func(), err error) {
	key := poolKey(rel)
	p.mu.Lock()
	lock, ok := p.locks[key]
	if !ok {
		lock = make(chan struct{}, 1)
		p.locks[key] = lock
	}
	p.mu.Unlock()
	return acquire(ctx, lock)
}

// poolKey is the key rel is kept under: the same for every way of writing
// the same path.
func poolKey(rel string) string {
	return strings.TrimPrefix(path.Clean("/"+rel), "/")
}
