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
	"time"

	bolt "go.etcd.io/bbolt"
)

// Bucket names within the bbolt database.
var (
	// bucketRepos is the primary bucket: name -> Repo (JSON).
	bucketRepos = []byte("repos")
	// bucketByUpdate is a secondary index: a sortable update-time key ->
	// name. Iterating it in forward order yields repositories most-recently
	// updated first.
	bucketByUpdate = []byte("by_update")
	// bucketByCreated is a secondary index: a sortable creation-time key ->
	// name. Iterating it in forward order yields repositories most-recently
	// created first.
	bucketByCreated = []byte("by_created")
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
		for _, name := range [][]byte{bucketRepos, bucketByUpdate, bucketByCreated} {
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

// List returns repositories ordered and paginated per opts (ties broken by
// name). It walks the matching time index, so no in-memory sort is needed.
func (s *BoltStore) List(ctx context.Context, opts ListOptions) ([]Repo, error) {
	idxName := bucketByUpdate
	if opts.OrderBy == OrderByCreated {
		idxName = bucketByCreated
	}

	var repos []Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		primary := tx.Bucket(bucketRepos)
		idx := tx.Bucket(idxName)

		skipped := 0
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
			if skipped < opts.Offset {
				skipped++
				continue
			}
			var r Repo
			if err := json.Unmarshal(raw, &r); err != nil {
				return fmt.Errorf("metadata: decode %q: %w", name, err)
			}
			repos = append(repos, r)
			if opts.Limit > 0 && len(repos) >= opts.Limit {
				break
			}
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
		byUpdate := tx.Bucket(bucketByUpdate)
		byCreated := tx.Bucket(bucketByCreated)

		// Remove any stale index entries for the previous times before
		// writing the new ones.
		if old := primary.Get(name); old != nil {
			var prev Repo
			if err := json.Unmarshal(old, &prev); err == nil {
				if err := byUpdate.Delete(timeKey(prev.LastUpdate, prev.Name)); err != nil {
					return err
				}
				if err := byCreated.Delete(timeKey(prev.Created, prev.Name)); err != nil {
					return err
				}
			}
		}

		if err := primary.Put(name, raw); err != nil {
			return err
		}
		if err := byUpdate.Put(timeKey(repo.LastUpdate, repo.Name), name); err != nil {
			return err
		}
		return byCreated.Put(timeKey(repo.Created, repo.Name), name)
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
			if err := tx.Bucket(bucketByUpdate).Delete(timeKey(r.LastUpdate, r.Name)); err != nil {
				return err
			}
			if err := tx.Bucket(bucketByCreated).Delete(timeKey(r.Created, r.Name)); err != nil {
				return err
			}
		}
		return primary.Delete(key)
	})
}

// timeKey builds a sortable index key for a repository from a timestamp. The
// time is encoded as big-endian (math.MaxInt64 - unixNano) so that forward
// cursor iteration yields the most recent times first; the name is appended to
// disambiguate repositories sharing a time. A zero time sorts last.
func timeKey(t time.Time, name string) []byte {
	key := make([]byte, 8+1+len(name))
	binary.BigEndian.PutUint64(key[:8], descendingStamp(t))
	key[8] = 0x00
	copy(key[9:], name)
	return key
}

// descendingStamp maps a time onto a uint64 that sorts most-recent-first under
// ascending byte order. A zero time maps to the largest value so such
// repositories sort last.
func descendingStamp(t time.Time) uint64 {
	if t.IsZero() {
		return math.MaxUint64
	}
	return math.MaxInt64 - uint64(t.UnixNano()) //nolint:gosec // unixNano is non-negative for post-epoch times
}
