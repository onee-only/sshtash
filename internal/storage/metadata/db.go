// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/storage"
)

// Bucket names within the bbolt database.
var (
	// bucketRepos is the primary bucket: name -> Repo (JSON).
	bucketRepos = []byte("repos")
	// bucketByUpdate and bucketByCreated are secondary indexes: a timeKey of
	// the update or creation time -> name.
	bucketByUpdate  = []byte("by_update")
	bucketByCreated = []byte("by_created")
	// bucketByPath is a secondary index too: Path -> name.
	bucketByPath = []byte("by_path")
	// bucketByFolded is one more: a foldedKey -> nothing, a key for each
	// name, as more may fold to one (named by an older sshtash).
	bucketByFolded = []byte("by_folded")
)

// BoltStore is a Store backed by a single bbolt database file. It keeps a
// primary bucket keyed by repository name and secondary indexes keyed by
// update and creation time. Every bucket iterates in ascending order, so a
// listing is a cursor walk (backwards for a descending one) with no in-memory
// sort.
//
// It satisfies Store and is safe for concurrent use: bbolt allows many
// concurrent readers with a single writer, which suits a read-mostly catalog.
type BoltStore struct {
	db *bolt.DB
}

var _ Store = (*BoltStore)(nil)

// openTimeout is how long OpenBolt waits for a database another process
// has open.
const openTimeout = time.Second

// Open opens (creating if necessary) the catalog of the data directory st,
// its database sshtash.db, and returns a BoltStore. The caller must Close
// the store when done. A catalog another process has open is an error,
// after a second's wait for it.
func Open(st *storage.Storage) (*BoltStore, error) {
	db, err := st.DB("sshtash")
	if err != nil {
		return nil, err
	}
	return newBolt(db)
}

// OpenBolt opens (creating if necessary) the bbolt database at path and
// returns a BoltStore: a catalog apart from any data directory's. The
// caller must Close the store when done. A database another process has
// open is an error, after waiting openTimeout for it.
func OpenBolt(path string) (*BoltStore, error) {
	db, err := bolt.Open(path, 0o600, &bolt.Options{Timeout: openTimeout})
	if err != nil {
		return nil, fmt.Errorf("metadata: open bolt db: %w", err)
	}
	return newBolt(db)
}

// newBolt is the BoltStore on db, its buckets made: it closes db, failing.
func newBolt(db *bolt.DB) (*BoltStore, error) {
	err := db.Update(func(tx *bolt.Tx) error {
		freshPath, freshFolded := tx.Bucket(bucketByPath) == nil, tx.Bucket(bucketByFolded) == nil
		for _, name := range [][]byte{bucketRepos, bucketByUpdate, bucketByCreated, bucketByPath, bucketByFolded} {
			if _, err := tx.CreateBucketIfNotExists(name); err != nil {
				return err
			}
		}
		if !freshPath && !freshFolded {
			return nil
		}
		// A database from before the path or folded index: it is made now.
		byPath, byFolded := tx.Bucket(bucketByPath), tx.Bucket(bucketByFolded)
		return tx.Bucket(bucketRepos).ForEach(func(name, raw []byte) error {
			if freshFolded {
				if err := byFolded.Put(foldedKey(string(name)), nil); err != nil {
					return err
				}
			}
			if !freshPath {
				return nil
			}
			var r Repo
			if err := json.Unmarshal(raw, &r); err != nil {
				return fmt.Errorf("metadata: decode %q: %w", name, err)
			}
			if r.Path == "" {
				return nil
			}
			return byPath.Put([]byte(r.Path), name)
		})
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

		keep := opts.Keeps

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

// Get returns the repository with the given name, or, if there is none,
// the one whose name it is in another case, if one alone is; else
// ErrNotFound.
func (s *BoltStore) Get(_ context.Context, name string) (Repo, error) {
	var r Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		var err error
		r, err = lookup(tx, name)
		return err
	})
	return r, err
}

// GetByPath returns the repository stored at path, or ErrNotFound.
func (s *BoltStore) GetByPath(_ context.Context, path string) (Repo, error) {
	var r Repo
	err := s.db.View(func(tx *bolt.Tx) error {
		name := tx.Bucket(bucketByPath).Get([]byte(path))
		if name == nil {
			return ErrNotFound
		}
		var err error
		r, err = get(tx, string(name))
		return err
	})
	return r, err
}

// Create adds repo, with its index entries, or returns ErrExists if its Name
// is taken, in any case.
func (s *BoltStore) Create(_ context.Context, repo Repo) error {
	if repo.Name == "" {
		return errNoName
	}
	return s.db.Update(func(tx *bolt.Tx) error {
		if taken(tx, repo.Name, "") {
			return ErrExists
		}
		return put(tx, repo)
	})
}

// Modify changes the repository named name (as Get finds it) as change
// says, in one transaction: what change is given is the record as it is,
// and nothing else changes it before what change returns is written. Its
// old record and index entries go, and the new ones are written, under a
// new name if change renames it. It returns ErrNotFound if there is no
// such repository, ErrExists if the new name is another's, in any case,
// and change's error, changing nothing, if it fails.
func (s *BoltStore) Modify(_ context.Context, name string, change func(Repo) (Repo, error)) (Repo, error) {
	var repo Repo
	err := s.db.Update(func(tx *bolt.Tx) error {
		prev, err := lookup(tx, name)
		if err != nil {
			return err
		}
		if repo, err = change(prev); err != nil {
			return err
		}
		if repo.Name == "" {
			return errNoName
		}
		if repo.Name != prev.Name && taken(tx, repo.Name, prev.Name) {
			return ErrExists
		}
		if err := remove(tx, prev); err != nil {
			return err
		}
		return put(tx, repo)
	})
	if err != nil {
		return Repo{}, err
	}
	return repo, nil
}

// Delete removes the repository with the given name (as Get finds it), if
// path is "" or its Path, and its index entries.
func (s *BoltStore) Delete(_ context.Context, name, path string) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		r, err := lookup(tx, name)
		if err != nil {
			return err
		}
		if path != "" && r.Path != path {
			return fmt.Errorf("%w: %s is stored elsewhere", ErrNotFound, name)
		}
		return remove(tx, r)
	})
}

// errNoName is returned for a repository with no name.
var errNoName = errors.New("metadata: repository name is required")

// get reads the repository named name in tx, or returns ErrNotFound.
func get(tx *bolt.Tx, name string) (Repo, error) {
	raw := tx.Bucket(bucketRepos).Get([]byte(name))
	if raw == nil {
		return Repo{}, ErrNotFound
	}
	var r Repo
	if err := json.Unmarshal(raw, &r); err != nil {
		return Repo{}, fmt.Errorf("metadata: decode %q: %w", name, err)
	}
	return r, nil
}

// lookup reads the repository named name in tx, or else the one whose name
// it is in another case, if one alone is (there may be more, named by an
// older sshtash); else it returns ErrNotFound.
func lookup(tx *bolt.Tx, name string) (Repo, error) {
	r, err := get(tx, name)
	if !errors.Is(err, ErrNotFound) {
		return r, err
	}
	names := folded(tx, name, "", 2)
	if len(names) != 1 {
		return Repo{}, ErrNotFound
	}
	return get(tx, names[0])
}

// taken reports whether a repository but the one named but has name, in
// any case.
func taken(tx *bolt.Tx, name, but string) bool {
	return len(folded(tx, name, but, 1)) > 0
}

// folded is the names, but but, that fold as name does, up to limit of
// them.
func folded(tx *bolt.Tx, name, but string, limit int) []string {
	prefix := foldedKey(name)[:len(FoldName(name))+1]
	var names []string
	c := tx.Bucket(bucketByFolded).Cursor()
	for k, _ := c.Seek(prefix); bytes.HasPrefix(k, prefix) && len(names) < limit; k, _ = c.Next() {
		if n := string(k[len(prefix):]); n != but {
			names = append(names, n)
		}
	}
	return names
}

// foldedKey is name's key in the folded index: it folded, a 0x00
// separator, and it as it is written.
func foldedKey(name string) []byte {
	return []byte(FoldName(name) + "\x00" + name)
}

// put writes repo's record and its index entries in tx.
func put(tx *bolt.Tx, repo Repo) error {
	raw, err := json.Marshal(repo)
	if err != nil {
		return fmt.Errorf("metadata: encode %q: %w", repo.Name, err)
	}
	name := []byte(repo.Name)
	if err := tx.Bucket(bucketRepos).Put(name, raw); err != nil {
		return err
	}
	if err := tx.Bucket(bucketByUpdate).Put(timeKey(repo.LastUpdate, repo.Name), name); err != nil {
		return err
	}
	if repo.Path != "" { // none to find it by
		if err := tx.Bucket(bucketByPath).Put([]byte(repo.Path), name); err != nil {
			return err
		}
	}
	if err := tx.Bucket(bucketByFolded).Put(foldedKey(repo.Name), nil); err != nil {
		return err
	}
	return tx.Bucket(bucketByCreated).Put(timeKey(repo.Created, repo.Name), name)
}

// remove deletes r's record and its index entries in tx.
func remove(tx *bolt.Tx, r Repo) error {
	if err := tx.Bucket(bucketByUpdate).Delete(timeKey(r.LastUpdate, r.Name)); err != nil {
		return err
	}
	if err := tx.Bucket(bucketByCreated).Delete(timeKey(r.Created, r.Name)); err != nil {
		return err
	}
	if err := tx.Bucket(bucketByFolded).Delete(foldedKey(r.Name)); err != nil {
		return err
	}
	// Another's, if two were stored at one path: it is left to it.
	if byPath := tx.Bucket(bucketByPath); r.Path != "" && string(byPath.Get([]byte(r.Path))) == r.Name {
		if err := byPath.Delete([]byte(r.Path)); err != nil {
			return err
		}
	}
	return tx.Bucket(bucketRepos).Delete([]byte(r.Name))
}

// timeKey builds a sortable index key for a repository from a timestamp: a
// flag byte (0x00 for a real time, 0x01 for a zero time, so zero times sort
// after every real one), the big-endian unixNano, a 0x00 separator, and the
// name to tell apart repositories sharing a time. A descending walk meets the
// zero-time keys first, so List defers them to keep them last.
//
// A time before 1970 is keyed as 1970 is: it sorts as the oldest, rather
// than, negative, as later than every time there is. (Keeping its order
// among such times would change the keys of every other time, and so of the
// indexes on disk.)
func timeKey(t time.Time, name string) []byte {
	key := make([]byte, 1+8+1+len(name)) // the separator stays 0x00
	if t.IsZero() {
		key[0] = 0x01
	} else {
		binary.BigEndian.PutUint64(key[1:9], uint64(max(t.UnixNano(), 0))) //nolint:gosec // not negative
	}
	copy(key[10:], name)
	return key
}
