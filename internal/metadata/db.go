// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"math"

	bolt "go.etcd.io/bbolt"
)

// Bucket names within the bbolt database.
var (
	// bucketRepos is the primary bucket: name -> Repo (JSON).
	bucketRepos = []byte("repos")
	// bucketByUpdate is the secondary index: a sortable update-time key ->
	// name. Iterating it in forward order yields repositories most-recently
	// updated first.
	bucketByUpdate = []byte("by_update")
)

// BoltStore is a Store backed by a single bbolt database file. It keeps a
// primary bucket keyed by repository name and a secondary index keyed by
// update time, so listings come out most-recently-updated first without an
// in-memory sort.
//
// It satisfies Store and is safe for concurrent use: bbolt allows many
// concurrent readers with a single writer, which suits a read-mostly catalog.
type BoltStore struct {
	db *bolt.DB
}

var _ Store = (*BoltStore)(nil)

// OpenBolt opens (creating if necessary) the bbolt database at path and
// returns a BoltStore. The caller must Close the store when done.
func OpenBolt(path string) (*BoltStore, error) {
	db, err := bolt.Open(path, 0o600, nil)
	if err != nil {
		return nil, fmt.Errorf("metadata: open bolt db: %w", err)
	}

	err = db.Update(func(tx *bolt.Tx) error {
		for _, name := range [][]byte{bucketRepos, bucketByUpdate} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, fmt.Errorf("metadata: init buckets: %w", err)
	}

	return &BoltStore{db: db}, nil
}

// Close closes the underlying database.
func (s *BoltStore) Close() error { return s.db.Close() }

// List returns every repository, most-recently-updated first (ties broken by
// name). It walks the update-time index, so no in-memory sort is needed.
func (s *BoltStore) List(ctx context.Context) ([]Repo, error) {
	var repos []Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		primary := tx.Bucket(bucketRepos)
		idx := tx.Bucket(bucketByUpdate)

		c := idx.Cursor()
		for k, name := c.First(); k != nil; k, name = c.Next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			raw := primary.Get(name)
			if raw == nil {
				// Index and primary are written together, so a missing
				// primary record means a corrupt index entry; skip it.
				continue
			}
			var r Repo
			if err := json.Unmarshal(raw, &r); err != nil {
				return fmt.Errorf("metadata: decode %q: %w", name, err)
			}
			repos = append(repos, r)
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repos, nil
}

// Get returns the repository with the given name, or ErrNotFound.
func (s *BoltStore) Get(_ context.Context, name string) (Repo, error) {
	var r Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		raw := tx.Bucket(bucketRepos).Get([]byte(name))
		if raw == nil {
			return ErrNotFound
		}
		return json.Unmarshal(raw, &r)
	})
	if err != nil {
		return Repo{}, err
	}
	return r, nil
}

// Put inserts or updates a repository by its Name, keeping the update-time
// index consistent in the same transaction.
func (s *BoltStore) Put(_ context.Context, repo Repo) error {
	if repo.Name == "" {
		return errors.New("metadata: repository name is required")
	}

	raw, err := json.Marshal(repo)
	if err != nil {
		return fmt.Errorf("metadata: encode %q: %w", repo.Name, err)
	}
	name := []byte(repo.Name)

	return s.db.Update(func(tx *bolt.Tx) error {
		primary := tx.Bucket(bucketRepos)
		idx := tx.Bucket(bucketByUpdate)

		// Remove any stale index entry for the previous update time before
		// writing the new one.
		if old := primary.Get(name); old != nil {
			var prev Repo
			if err := json.Unmarshal(old, &prev); err == nil {
				if err := idx.Delete(updateKey(prev)); err != nil {
					return err
				}
			}
		}

		if err := primary.Put(name, raw); err != nil {
			return err
		}
		return idx.Put(updateKey(repo), name)
	})
}

// Delete removes the repository with the given name and its index entry.
func (s *BoltStore) Delete(_ context.Context, name string) error {
	key := []byte(name)
	return s.db.Update(func(tx *bolt.Tx) error {
		primary := tx.Bucket(bucketRepos)
		raw := primary.Get(key)
		if raw == nil {
			return ErrNotFound
		}
		var r Repo
		if err := json.Unmarshal(raw, &r); err == nil {
			if err := tx.Bucket(bucketByUpdate).Delete(updateKey(r)); err != nil {
				return err
			}
		}
		return primary.Delete(key)
	})
}

// updateKey builds the sortable index key for a repository. The time is encoded
// as big-endian (math.MaxInt64 - unixNano) so that forward cursor iteration
// yields the most recent updates first; the name is appended to disambiguate
// repositories sharing an update time. A zero LastUpdate sorts last.
func updateKey(r Repo) []byte {
	key := make([]byte, 8+1+len(r.Name))
	binary.BigEndian.PutUint64(key[:8], descendingStamp(r))
	key[8] = 0x00
	copy(key[9:], r.Name)
	return key
}

// descendingStamp maps a repository's update time onto a uint64 that sorts
// most-recent-first under ascending byte order. A zero time maps to the
// largest value so such repositories sort last.
func descendingStamp(r Repo) uint64 {
	if r.LastUpdate.IsZero() {
		return math.MaxUint64
	}
	return math.MaxInt64 - uint64(r.LastUpdate.UnixNano()) //nolint:gosec // unixNano is non-negative for post-epoch times
}
