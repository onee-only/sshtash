// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost

import (
	"bytes"
	"errors"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/plugin"
)

// bucketPlugins is the bucket the plugins' own are in, one for each, by
// name.
var bucketPlugins = []byte("plugins")

// kv is a plugin's KV: its bucket of bucketPlugins.
type kv struct {
	db   *bolt.DB
	name []byte
}

func (s kv) View(fn func(plugin.Bucket) error) error {
	return s.db.View(func(tx *bolt.Tx) error {
		var b *bolt.Bucket
		if all := tx.Bucket(bucketPlugins); all != nil {
			b = all.Bucket(s.name)
		}
		return fn(bucket{b: b})
	})
}

func (s kv) Update(fn func(plugin.Bucket) error) error {
	return s.db.Update(func(tx *bolt.Tx) error {
		all, err := tx.CreateBucketIfNotExists(bucketPlugins)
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
var errReadOnly = errors.New("plugin: the bucket is read in View: change it in Update")

// bucket is a plugin.Bucket over a bbolt one: nil, in View, for one not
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

func (b bucket) Bucket(name []byte) (plugin.Bucket, error) {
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
