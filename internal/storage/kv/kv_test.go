// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package kv_test

import (
	"errors"
	"slices"
	"testing"

	"github.com/onee-only/sshtash/internal/storage"
	"github.com/onee-only/sshtash/internal/storage/kv"
)

// TestKV checks each store of a database is its own, kept across its
// reopening, and read only in View.
func TestKV(t *testing.T) {
	st, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := kv.Open(st, "stores")
	if err != nil {
		t.Fatal(err)
	}
	if err := db.KV("a").Update(func(b kv.Bucket) error {
		inner, err := b.Bucket([]byte("in"))
		if err != nil {
			return err
		}
		return errors.Join(b.Put([]byte("k"), []byte("a's")), inner.Put([]byte("x"), []byte("y")))
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.KV("b").View(func(b kv.Bucket) error {
		if v := b.Get([]byte("k")); v != nil {
			t.Errorf("b has a's key: %q", v)
		}
		if err := b.Put([]byte("k"), nil); err == nil {
			t.Error("Put in View")
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if err := db.Close(); err != nil {
		t.Fatal(err)
	}

	if db, err = kv.Open(st, "stores"); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	if err := db.KV("a").View(func(b kv.Bucket) error {
		inner, err := b.Bucket([]byte("in"))
		if err != nil {
			return err
		}
		if string(b.Get([]byte("k"))) != "a's" || string(inner.Get([]byte("x"))) != "y" {
			t.Errorf("reopened, a has %q and %q", b.Get([]byte("k")), inner.Get([]byte("x")))
		}
		if missing, err := b.Bucket([]byte("missing")); err != nil || missing.Get([]byte("k")) != nil {
			t.Errorf("a missing bucket: %v", err)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestForEach checks ForEach walks the keys of a prefix, in order, until
// its fn fails.
func TestForEach(t *testing.T) {
	st, err := storage.Open(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	db, err := kv.Open(st, "stores")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = db.Close() })
	store := db.KV("a")
	if err := store.Update(func(b kv.Bucket) error {
		for _, k := range []string{"y/1", "x/2", "x/1", "x"} {
			if err := b.Put([]byte(k), []byte("v"+k)); err != nil {
				return err
			}
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	stop := errors.New("stop")
	_ = store.View(func(b kv.Bucket) error {
		var keys []string
		if err := b.ForEach([]byte("x/"), func(k, v []byte) error {
			if string(v) != "v"+string(k) {
				t.Errorf("%s = %q", k, v)
			}
			keys = append(keys, string(k))
			return nil
		}); err != nil {
			t.Fatal(err)
		}
		if !slices.Equal(keys, []string{"x/1", "x/2"}) {
			t.Errorf("x/ keys %v", keys)
		}
		n := 0
		if err := b.ForEach(nil, func(k, v []byte) error { n++; return stop }); !errors.Is(err, stop) || n != 1 {
			t.Errorf("stopped: %v, after %d", err, n)
		}
		return nil
	})
}
