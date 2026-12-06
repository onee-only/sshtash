// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package host_test

import (
	"context"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/kv"
)

// TestKV checks each plugin is given a store of its own, kept across a
// restart (what a store is, storage/kv's tests check).
func TestKV(t *testing.T) {
	w := newWorld(t)
	kvs := map[string]kv.KV{}
	mk := func(name string) plugin.Manifest {
		return manifest(name, &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
			kvs[name] = h.KV
			return plugin.Hooks{}, nil
		}})
	}
	tables := map[string]any{"a": map[string]any{}, "b": map[string]any{}}
	h := start(t, w, tables, mk("a"), mk("b"))
	if err := kvs["a"].Update(func(b kv.Bucket) error { return b.Put([]byte("k"), []byte("a's")) }); err != nil {
		t.Fatal(err)
	}
	_ = h.Stop(context.Background())

	start(t, w, tables, mk("a"), mk("b"))
	_ = kvs["a"].View(func(b kv.Bucket) error {
		if v := b.Get([]byte("k")); string(v) != "a's" {
			t.Errorf("restarted, a has %q", v)
		}
		return nil
	})
	_ = kvs["b"].View(func(b kv.Bucket) error {
		if v := b.Get([]byte("k")); v != nil {
			t.Errorf("b has a's key: %q", v)
		}
		return nil
	})
}

// TestKVApart checks the plugins' store is a database of its own in the
// data directory: a plugin writing to it holds up no write to the catalog.
func TestKVApart(t *testing.T) {
	w := newWorld(t)
	var store kv.KV
	start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
		store = h.KV
		return plugin.Hooks{}, nil
	}}))
	if _, err := os.Stat(filepath.Join(w.data, "plugins.db")); err != nil {
		t.Fatalf("no plugins.db in the data directory: %v", err)
	}

	writing, done := make(chan struct{}), make(chan struct{})
	go func() {
		_ = store.Update(func(b kv.Bucket) error {
			close(writing)
			<-done
			return b.Put([]byte("k"), []byte("v"))
		})
	}()
	<-writing
	defer close(done)
	created := make(chan error, 1)
	go func() {
		_, err := w.manage.Create(t.Context(), repos.Change{Name: "while-writing"})
		created <- err
	}()
	select {
	case err := <-created:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the catalog waited for a plugin's write")
	}
}
