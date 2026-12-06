// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package kv is stores of keys and values, each a bucket of its own in a
// database of the data directory's, for those that keep their data apart:
// the plugins, one each.
package kv

import (
	"bytes"
	"errors"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/storage"
)

// KV is a store: a bucket of its own, in transactions. A transaction's fn
// sees the store as it is, alone; Update's changes are kept if fn returns
// nil, and none of them otherwise.
type KV interface {
	View(fn func(b Bucket) error) error
	Update(fn func(b Bucket) error) error
}

// Bucket is keys and their values, in order of their bytes, and buckets
// within. What it returns is good until its transaction ends: a value kept
// longer is copied.
type Bucket interface {
	// Get is key's value, nil if there is none.
	Get(key []byte) []byte
	// Put sets key's value. Only in Update.
	Put(key, value []byte) error
	// Delete removes key, if it is there. Only in Update.
	Delete(key []byte) error
	// ForEach calls fn for each key starting with prefix, in order, until
	// fn returns an error, which ForEach returns.
	ForEach(prefix []byte, fn func(key, value []byte) error) error
	// Bucket is the bucket within named name, made if there is none and
	// this is Update; in View, a missing one is an empty bucket.
	Bucket(name []byte) (Bucket, error)
}

// DB is a database of stores, the data directory's name.db, its stores in
// its bucket name, one for each, by name.
type DB struct {
	db   *bolt.DB
	name []byte
}

// Open opens the database name of st (see storage.Storage.DB).
func Open(st *storage.Storage, name string) (*DB, error) {
	db, err := st.DB(name)
	if err != nil {
		return nil, err
	}
	return &DB{db: db, name: []byte(name)}, nil
}

// Close closes the database.
func (d *DB) Close() error { return d.db.Close() }

// KV is the store name, made at its first Update.
func (d *DB) KV(name string) KV { return kv{d: d, name: []byte(name)} }

// kv is a store: its bucket of the DB's.
type kv struct {
	d    *DB
	name []byte
}

func (s kv) View(fn func(Bucket) error) error {
	return s.d.db.View(func(tx *bolt.Tx) error {
		var b *bolt.Bucket
		if all := tx.Bucket(s.d.name); all != nil {
			b = all.Bucket(s.name)
		}
		return fn(bucket{b: b})
	})
}

func (s kv) Update(fn func(Bucket) error) error {
	return s.d.db.Update(func(tx *bolt.Tx) error {
		all, err := tx.CreateBucketIfNotExists(s.d.name)
		if err != nil {
			return err
		}
		b, err := all.CreateBucketIfNotExists(s.name)
		if err != nil {
			return err
		}
		return fn(bucket{b: b, writable: true})
	})
}

// errReadOnly is what changing a bucket in View is.
var errReadOnly = errors.New("kv: the bucket is read in View: change it in Update")

// bucket is a Bucket over a bbolt one: nil, in View, for one not
// made yet, which is empty.
type bucket struct {
	b        *bolt.Bucket
	writable bool
}

func (b bucket) Get(key []byte) []byte {
	if b.b == nil {
		return nil
	}
	return b.b.Get(key)
}

func (b bucket) Put(key, value []byte) error {
	if !b.writable {
		return errReadOnly
	}
	return b.b.Put(key, value)
}

func (b bucket) Delete(key []byte) error {
	if !b.writable {
		return errReadOnly
	}
	return b.b.Delete(key)
}

func (b bucket) ForEach(prefix []byte, fn func(key, value []byte) error) error {
	if b.b == nil {
		return nil
	}
	c := b.b.Cursor()
	for k, v := c.Seek(prefix); k != nil && bytes.HasPrefix(k, prefix); k, v = c.Next() {
		if v == nil {
			continue // a bucket within
		}
		if err := fn(k, v); err != nil {
			return err
		}
	}
	return nil
}

func (b bucket) Bucket(name []byte) (Bucket, error) {
	switch {
	case b.writable:
		child, err := b.b.CreateBucketIfNotExists(name)
		if err != nil {
			return nil, err
		}
		return bucket{b: child, writable: true}, nil
	case b.b == nil:
		return bucket{}, nil
	}
	return bucket{b: b.b.Bucket(name)}, nil
}
