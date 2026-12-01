// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"sync"
	"weak"
)

// kin are the handles open to one repository: those a Pool has opened of
// it, the one it keeps and those it let go of that are still held, or the
// one Open opens. They share the lock of its refs, so that none reads a ref
// another writes (see lockedRefs), and each learns of the packs any of them
// writes, before any ref points into them (see reindex).
type kin struct {
	refs sync.RWMutex

	mu      sync.Mutex
	handles []weak.Pointer[Repository]
}

// add makes r one of k.
func (k *kin) add(r *Repository) {
	k.mu.Lock()
	defer k.mu.Unlock()
	k.handles = append(k.live(), weak.Make(r))
}

// live is what of k's handles are still held, k.mu held: those let go of
// are dropped.
func (k *kin) live() []weak.Pointer[Repository] {
	held := k.handles[:0]
	for _, h := range k.handles {
		if h.Value() != nil {
			held = append(held, h)
		}
	}
	clear(k.handles[len(held):])
	return held
}

// reindex has each of k's handles find the packs written to the repository
// since it last looked.
func (k *kin) reindex() error {
	k.mu.Lock()
	k.handles = k.live()
	handles := make([]*Repository, 0, len(k.handles))
	for _, h := range k.handles {
		if r := h.Value(); r != nil {
			handles = append(handles, r)
		}
	}
	k.mu.Unlock()
	var errs []error
	for _, r := range handles {
		errs = append(errs, r.storage.Reindex())
	}
	return errors.Join(errs...)
}
