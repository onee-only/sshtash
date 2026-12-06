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
	"github.com/go-git/go-git/v6/storage"
)

// UploadPack serves one git-upload-pack exchange, the server side of a clone,
// fetch or ls-remote: it advertises the repository's refs on out, then reads
// the client's request from in and sends back the pack it asks for. The
// protocol version comes from gitProtocol, the client's GIT_PROTOCOL value
// ("version=2"); empty means version 0.
//
// out is closed when the exchange ends, which tells the client the server is
// done; in is not closed. A fetch waits for a slot of its own (see Limits.Fetches)
// and stops when ctx is done.
func (r *Repository) UploadPack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	release, err := r.bounds.fetch.Acquire(ctx)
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
// pushes' own (see Limits.Pushes), and stops when ctx is done.
func (r *Repository) ReceivePack(ctx context.Context, in io.Reader, out io.WriteCloser, gitProtocol string) error {
	return r.ReceivePackChecked(ctx, in, out, gitProtocol, nil)
}

// RefUpdate is a ref a push changes (see plugin.Hooks.PreReceive): Name
// from Old to New, full hashes. Old is "" for a ref the push creates, New
// "" for one it deletes.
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
	release, err := r.bounds.push.Acquire(ctx)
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
	// receive-pack returns the first ref's error alone, which may be the
	// client's (told to it, and no failure of the push) while a later ref
	// failed to be written; the storage keeps those, every one.
	if err == nil || clientError(err) || errors.Is(push.failed, err) {
		err = push.failed
	} else {
		err = errors.Join(err, push.failed)
	}
	// Whatever was written, however far the push got.
	return errors.Join(err, r.kin.reindex())
}

// clientError reports whether err, a ref's in a push, is the client's: a
// ref refused, named as none may be, changed meanwhile or not as it says,
// or to point at what it did not send. The client is told; it is no
// failure of the server.
func clientError(err error) bool {
	return errors.Is(err, ErrRefused) || errors.Is(err, storage.ErrReferenceHasChanged) ||
		errors.Is(err, transport.ErrUpdateReference) || errors.Is(err, transport.ErrMissingObject) ||
		errors.Is(err, transport.ErrFunnyRefname)
}

// pushStorage is a storage of its own to receive a push through. It guards
// the default branch by default; a mirror fetch, which follows its remote,
// clears protectHead.
func (r *Repository) pushStorage() *pushStorage {
	return &pushStorage{
		lockedRefs:  lockedRefs{Storage: newStorage(r.dotgit, pushCacheSize), mu: r.storage.mu},
		kin:         r.kin,
		protectHead: true,
	}
}

// pushCacheSize is how much of the objects it reads a push keeps decoded.
const pushCacheSize = 8 * cache.MiByte

// pushStorage is the storage a push is received through: one of its own,
// over the repository's files, whose refs are not written before the
// repository's handles know of the packs they may point into.
type pushStorage struct {
	lockedRefs
	kin *kin

	once      sync.Once
	reindexed error

	check RefCheck // asked about each ref before it is changed, if not nil
	// failed is what failed of writing the refs that is no client's (see
	// clientError).
	failed error
	// protectHead refuses deleting the branch HEAD points at, as a push
	// may not leave a repository without a default branch; a mirror fetch,
	// following its remote, clears it.
	protectHead bool
}

// reindex has the repository's handles find the pack written, once: a
// push writes its pack, then its refs.
func (s *pushStorage) reindex() error {
	s.once.Do(func() { s.reindexed = s.kin.reindex() })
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

// fail is err, of writing a ref, kept if it is no client's.
func (s *pushStorage) fail(err error) error {
	if err != nil && !clientError(err) {
		s.failed = errors.Join(s.failed, err)
	}
	return err
}

// SetReference creates a ref: receive-pack updates through
// CheckAndSetReference.
func (s *pushStorage) SetReference(ref *plumbing.Reference) error {
	if err := s.reindex(); err != nil {
		return s.fail(err)
	}
	if err := s.allow(ref.Name(), plumbing.ZeroHash, ref.Hash()); err != nil {
		return s.fail(err)
	}
	return s.fail(s.lockedRefs.SetReference(ref))
}

func (s *pushStorage) CheckAndSetReference(ref, old *plumbing.Reference) error {
	if err := s.reindex(); err != nil {
		return s.fail(err)
	}
	from := plumbing.ZeroHash
	if old != nil {
		from = old.Hash()
	}
	if err := s.allow(ref.Name(), from, ref.Hash()); err != nil {
		return s.fail(err)
	}
	return s.fail(s.lockedRefs.CheckAndSetReference(ref, old))
}

func (s *pushStorage) RemoveReference(name plumbing.ReferenceName) error {
	if err := s.head(name); err != nil {
		return s.fail(err)
	}
	if s.check != nil {
		current, err := s.Reference(name)
		if err != nil {
			return s.fail(err)
		}
		if err := s.allow(name, current.Hash(), plumbing.ZeroHash); err != nil {
			return s.fail(err)
		}
	}
	return s.fail(s.lockedRefs.RemoveReference(name))
}

// ErrHeadDeletion is what deleting the branch HEAD points at fails with: a
// repository without that branch has no default branch to browse or clone,
// as git itself refuses on a non-bare push.
var ErrHeadDeletion = errors.New("deletion of the default branch prohibited")

// head refuses deleting name if it is the branch HEAD points at. A detached
// or branchless HEAD protects nothing, as a ref it does not name.
func (s *pushStorage) head(name plumbing.ReferenceName) error {
	if !s.protectHead {
		return nil
	}
	head, err := s.Reference(plumbing.HEAD)
	if errors.Is(err, plumbing.ErrReferenceNotFound) {
		return nil
	}
	if err != nil {
		return err
	}
	if head.Type() == plumbing.SymbolicReference && head.Target() == name {
		return refusal{ErrHeadDeletion}
	}
	return nil
}
