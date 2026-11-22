// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"
)

// Bucket names within the bbolt database.
var (
	// bucketRepos is the primary bucket: name -> Repo (JSON).
	bucketRepos = []byte("repos")
	// bucketByUpdate is a secondary index: a sortable update-time key ->
	// name. Iterating it in forward order yields repositories oldest-updated
	// first (ascending), with zero-time records last.
	bucketByUpdate = []byte("by_update")
	// bucketByCreated is a secondary index: a sortable creation-time key ->
	// name. Iterating it in forward order yields repositories oldest-created
	// first (ascending), with zero-time records last.
	bucketByCreated = []byte("by_created")
)

// BoltStore is a Store backed by a single bbolt database file. It keeps a
// primary bucket keyed by repository name and secondary indexes keyed by
// update and creation time, all in ascending byte order, so listings come out
// ordered by a cursor walk without an in-memory sort.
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

// List returns repositories ordered, filtered, and paginated per opts.
//
// Every bucket is stored in ascending byte order: the primary bucket by name,
// the secondary indexes by (zero-flag, time, name). So a forward cursor always
// yields ascending order and no in-memory sort is needed; a descending listing
// simply walks the cursor backwards. Zero-time records are encoded to sort
// last, so ascending needs no special handling, while a descending time walk
// meets them first and defers them to the end.
func (s *BoltStore) List(ctx context.Context, opts ListOptions) ([]Repo, error) {
	var repos []Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		primary := tx.Bucket(bucketRepos)

		var c *bolt.Cursor
		byName := opts.OrderBy == OrderByName
		if byName {
			c = primary.Cursor()
		} else {
			idxName := bucketByUpdate
			if opts.OrderBy == OrderByCreated {
				idxName = bucketByCreated
			}
			c = tx.Bucket(idxName).Cursor()
		}

		// Forward iteration is ascending for every bucket; reverse it for a
		// descending listing.
		asc := opts.Direction == DirAsc
		start, next := c.First, c.Next
		if !asc {
			start, next = c.Last, c.Prev
		}

		keep := func(r Repo) bool { return matchesQuery(r, opts.Query) }

		skipped := 0
		var zeroLast []Repo // zero-time records deferred to the end (descending time walk)
		// emit applies the query filter and offset/limit to a record, appending
		// it when it qualifies. It returns false once the limit is reached,
		// signalling the caller to stop iterating.
		emit := func(r Repo) bool {
			if !keep(r) {
				return true
			}
			if skipped < opts.Offset {
				skipped++
				return true
			}
			repos = append(repos, r)
			return opts.Limit <= 0 || len(repos) < opts.Limit
		}

		for k, v := start(); k != nil; k, v = next() {
			if err := ctx.Err(); err != nil {
				return err
			}
			// For the name bucket the value is the Repo JSON; for a time index
			// the value is the name pointing back into the primary bucket.
			raw := v
			if !byName {
				raw = primary.Get(v)
				if raw == nil {
					// Index and primary are written together, so a missing
					// primary record means a corrupt index entry; skip it.
					continue
				}
			}
			var r Repo
			if err := json.Unmarshal(raw, &r); err != nil {
				return fmt.Errorf("metadata: decode %q: %w", k, err)
			}
			// A descending time walk meets zero-time records first; hold them
			// back so they still come last.
			if !asc && !byName && orderTime(r, opts.OrderBy).IsZero() {
				if keep(r) {
					zeroLast = append(zeroLast, r)
				}
				continue
			}
			if !emit(r) {
				return nil
			}
		}
		for _, r := range zeroLast {
			if !emit(r) {
				return nil
			}
		}
		return nil
	})
	if err != nil {
		return nil, err
	}
	return repos, nil
}

// orderTime returns the timestamp a repository is ordered by for a time-based
// OrderBy.
func orderTime(r Repo, by OrderBy) time.Time {
	if by == OrderByCreated {
		return r.Created
	}
	return r.LastUpdate
}

// matchesQuery reports whether a repository matches a filter query: an empty
// query matches everything, otherwise the (case-insensitive) query must be a
// substring of the repository's name or description.
func matchesQuery(r Repo, query string) bool {
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	return strings.Contains(strings.ToLower(r.Name), q) ||
		strings.Contains(strings.ToLower(r.Description), q)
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

// timeKey builds a sortable index key for a repository from a timestamp. Every
// bucket is stored in ascending byte order, so the time is encoded plainly: a
// leading flag byte (0x00 for a real time, 0x01 for a zero time) keeps
// zero-time records after all real times, followed by the big-endian unixNano,
// then the name to disambiguate repositories sharing a time.
//
// Because zero-time records sort last under forward (ascending) iteration, an
// ascending listing needs no special handling; a descending listing walks the
// cursor backwards and so must defer the zero-time records it meets first.
func timeKey(t time.Time, name string) []byte {
	key := make([]byte, 1+8+1+len(name))
	if t.IsZero() {
		key[0] = 0x01
	} else {
		binary.BigEndian.PutUint64(key[1:9], uint64(t.UnixNano())) //nolint:gosec // unixNano is non-negative for post-epoch times
	}
	key[9] = 0x00
	copy(key[10:], name)
	return key
}
