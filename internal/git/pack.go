// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"io"
	"sync"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// UploadPack serves one git-upload-pack exchange, the server side of a clone,
// fetch or ls-remote: it advertises the repository's refs on out, then reads
// the client's request from in and sends back the pack it asks for. The
// protocol version comes from gitProtocol, the client's GIT_PROTOCOL value
// ("version=2"); empty means version 0.
//
// out is closed when the exchange ends, which tells the client the server is
// done; in is not closed. A fetch waits for a slot of its own (see packSlots)
// and stops when ctx is done.
func (r *Repository) UploadPack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	release, err := acquire(ctx, packSlots)
	if err != nil {
		return err
	}
	defer release()

	return transport.UploadPack(ctx, r.repo.Storer, io.NopCloser(in), out,
		&transport.UploadPackRequest{GitProtocol: gitProtocol})
}

// ReceivePack serves one git-receive-pack exchange, the server side of a
// push: it advertises the repository's refs on out, then reads the client's
// ref updates and the pack carrying their objects from in, stores them, and
// reports on each update. The protocol version comes from gitProtocol, as for
// UploadPack.
//
// Any update the client asks for is made, a forced one or a deletion too;
// the caller decides who may push. Two pushes to the same repository must
// not run at once: the caller serializes them (see Pool.Lock). out is
// closed when the exchange ends; in is not. A push waits for a slot, of the
// pushes' own (see pushSlots), and stops when ctx is done.
func (r *Repository) ReceivePack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	return r.ReceivePackChecked(ctx, in, out, gitProtocol, nil)
}

// RefUpdate is one ref a push changes: Name from Old to New, full hashes.
// Old is "" for a ref the push creates, New "" for one it deletes.
type RefUpdate struct {
	Name, Old, New string
}

// RefCheck decides whether a push may make u. Its error refuses that ref
// alone, and is what the client is told of it; the push's other refs go on.
type RefCheck func(u RefUpdate) error

// ReceivePackChecked is ReceivePack, asking check, if not nil, about each
// ref before it is changed. The push's objects are in the repository by
// then: check may read the commits the ref is to point at. A ref refused is
// reported to the client as refused, and is not an error of the push.
func (r *Repository) ReceivePackChecked(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string, check RefCheck) error {
	release, err := acquire(ctx, pushSlots)
	if err != nil {
		return err
	}
	defer release()

	// Received through a storage of its own: go-git closes the packs a
	// storage has open as it starts writing a pack to it, under whatever
	// is reading them (a clone). The handle's storage learns of the new
	// pack before any ref points into it, and its refs are locked as its
	// own are (see lockedRefs).
	push := r.pushStorage()
	push.check = check
	defer func() { _ = push.Close() }()
	err = transport.ReceivePack(ctx, push, io.NopCloser(in), out,
		&transport.ReceivePackRequest{GitProtocol: gitProtocol})
	if errors.Is(err, ErrRefused) {
		// The client was told; refusing a ref is no failure of the push.
		// (receive-pack returns the first ref's error only: this is it.)
		err = nil
	}
	// Whatever was written, however far the push got.
	return errors.Join(err, r.storage.Reindex())
}

// pushStorage is a storage of its own to receive a push through.
func (r *Repository) pushStorage() *pushStorage {
	return &pushStorage{
		lockedRefs: lockedRefs{Storage: newStorage(r.dotgit, pushCacheSize), mu: r.storage.mu},
		shared:     r.storage.Storage,
	}
}

// pushCacheSize is how much of the objects it reads a push keeps decoded.
const pushCacheSize = 8 * cache.MiByte

// pushStorage is the storage a push is received through: one of its own,
// over the repository's files, whose refs are not written before the
// repository's handle, shared, knows of the packs they may point into.
type pushStorage struct {
	lockedRefs
	shared *filesystem.Storage

	once      sync.Once
	reindexed error

	check RefCheck // asked about each ref before it is changed, if not nil
}

// reindex has the shared storage find the pack written, once: a push
// writes its pack, then its refs.
func (s *pushStorage) reindex() error {
	s.once.Do(func() { s.reindexed = s.shared.Reindex() })
	return s.reindexed
}

// allow asks check about changing name from old to new.
func (s *pushStorage) allow(name plumbing.ReferenceName, old, new plumbing.Hash) error {
	if s.check == nil {
		return nil
	}
	hex := func(h plumbing.Hash) string {
		if h.IsZero() {
			return ""
		}
		return h.String()
	}
	if err := s.check(RefUpdate{Name: string(name), Old: hex(old), New: hex(new)}); err != nil {
		return refusal{err}
	}
	return nil
}

// ErrRefused is what a ref RefCheck refused fails with.
var ErrRefused = errors.New("git: refused")

// refusal is a RefCheck's error, said as it is to the client.
type refusal struct{ err error }

func (r refusal) Error() string   { return r.err.Error() }
func (r refusal) Unwrap() []error { return []error{r.err, ErrRefused} }

// SetReference creates a ref: receive-pack updates through
// CheckAndSetReference.
func (s *pushStorage) SetReference(ref *plumbing.Reference) error {
	if err := s.reindex(); err != nil {
		return err
	}
	if err := s.allow(ref.Name(), plumbing.ZeroHash, ref.Hash()); err != nil {
		return err
	}
	return s.lockedRefs.SetReference(ref)
}

func (s *pushStorage) CheckAndSetReference(ref, old *plumbing.Reference) error {
	if err := s.reindex(); err != nil {
		return err
	}
	from := plumbing.ZeroHash
	if old != nil {
		from = old.Hash()
	}
	if err := s.allow(ref.Name(), from, ref.Hash()); err != nil {
		return err
	}
	return s.lockedRefs.CheckAndSetReference(ref, old)
}

func (s *pushStorage) RemoveReference(name plumbing.ReferenceName) error {
	if s.check != nil {
		current, err := s.Reference(name)
		if err != nil {
			return err
		}
		if err := s.allow(name, current.Hash(), plumbing.ZeroHash); err != nil {
			return err
		}
	}
	return s.lockedRefs.RemoveReference(name)
}
