// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"sync"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// lockedRefs is a repository's storage whose refs are not read while they
// are written. go-git writes a ref file in place, truncating it first, so
// one read meanwhile may find it empty or half written: the push that
// writes it would show a reader a ref that is not there, or a hash that is
// no object. A handle's readers and writers take turns here; a Pool's
// shared handle so covers everyone in the process.
type lockedRefs struct {
	*filesystem.Storage
	mu *sync.RWMutex
	// seen is the packs the storage was last indexed against, for its
	// reads to find a repack's (see repack.go); nil for a push's, whose
	// reads are of what it receives.
	seen *packsSeen
}

func (s lockedRefs) SetReference(ref *plumbing.Reference) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Storage.SetReference(ref)
}

func (s lockedRefs) CheckAndSetReference(ref, old *plumbing.Reference) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Storage.CheckAndSetReference(ref, old)
}

func (s lockedRefs) RemoveReference(name plumbing.ReferenceName) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Storage.RemoveReference(name)
}

func (s lockedRefs) PackRefs() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.Storage.PackRefs()
}

func (s lockedRefs) Reference(name plumbing.ReferenceName) (*plumbing.Reference, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Storage.Reference(name)
}

// IterReferences reads every ref at once, so they are read in one turn.
func (s lockedRefs) IterReferences() (storer.ReferenceIter, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Storage.IterReferences()
}

func (s lockedRefs) CountLooseRefs() (int, error) {
	s.mu.RLock()
	defer s.mu.RUnlock()
	return s.Storage.CountLooseRefs()
}
