// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"io/fs"
	"slices"
	"sync"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/storage/filesystem/dotgit"
)

// packsSeen is the packs a handle's storage was last indexed against, for
// it to learn of a repack done by another process (git gc, git repack):
// the packs it knows of may be gone, and the objects they had in another,
// which it reads only once it indexes the packs again. It learns so as it
// misses an object.
type packsSeen struct {
	mu    sync.Mutex
	packs []plumbing.Hash // sorted
}

// repacked has s index its packs again if they are not those it was last
// indexed against, and reports whether it did: a read it missed may then
// find what it looked for.
func (p *packsSeen) repacked(s *filesystem.Storage) bool {
	packs, err := s.ObjectPacks()
	if err != nil {
		return false
	}
	slices.SortFunc(packs, func(a, b plumbing.Hash) int { return a.Compare(b.Bytes()) })
	p.mu.Lock()
	defer p.mu.Unlock()
	if slices.Equal(packs, p.packs) {
		return false
	}
	if err := s.Reindex(); err != nil {
		return false
	}
	// The packs gone are let go of: a handle open on one keeps its space.
	_ = s.CloseIdleDescriptors()
	p.packs = packs
	return true
}

// missed reports whether err, an object's read's, may be for the packs
// read being out of date: the object not found, or its pack gone.
func missed(err error) bool {
	return errors.Is(err, plumbing.ErrObjectNotFound) || errors.Is(err, dotgit.ErrPackfileNotFound) ||
		errors.Is(err, fs.ErrNotExist)
}

func (s lockedRefs) EncodedObject(t plumbing.ObjectType, h plumbing.Hash) (plumbing.EncodedObject, error) {
	o, err := s.Storage.EncodedObject(t, h)
	if err != nil && s.seen != nil && missed(err) && s.seen.repacked(s.Storage) {
		o, err = s.Storage.EncodedObject(t, h)
	}
	return o, err
}

func (s lockedRefs) HasEncodedObject(h plumbing.Hash) error {
	err := s.Storage.HasEncodedObject(h)
	if err != nil && s.seen != nil && missed(err) && s.seen.repacked(s.Storage) {
		err = s.Storage.HasEncodedObject(h)
	}
	return err
}

func (s lockedRefs) EncodedObjectSize(h plumbing.Hash) (int64, error) {
	size, err := s.Storage.EncodedObjectSize(h)
	if err != nil && s.seen != nil && missed(err) && s.seen.repacked(s.Storage) {
		size, err = s.Storage.EncodedObjectSize(h)
	}
	return size, err
}
