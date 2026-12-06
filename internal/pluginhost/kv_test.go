// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost_test

import (
	"context"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
)

// TestKV checks a plugin's store keeps what it is given across a restart,
// apart from the other plugins', and refuses changes in View.
func TestKV(t *testing.T) {
	w := newWorld(t)
	kvs := map[string]api.KV{}
	mk := func(name string) plugin.Manifest {
		return manifest(name, &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
			kvs[name] = h.KV()
			return plugin.Hooks{}, nil
		}})
	}
	tables := map[string]any{"a": map[string]any{}, "b": map[string]any{}}
	h := start(t, w, tables, mk("a"), mk("b"))
	err := kvs["a"].Update(func(b api.Bucket) error {
		for _, k := range []string{"x/1", "x/2", "y/1"} {
			if err := b.Put([]byte(k), []byte("v"+k)); err != nil {
				return err
			}
		}
		inner, err := b.Bucket([]byte("inner"))
		if err != nil {
			return err
		}
		return inner.Put([]byte("k"), []byte("deep"))
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = h.Stop(context.Background())

	h = start(t, w, tables, mk("a"), mk("b"))
	err = kvs["a"].View(func(b api.Bucket) error {
		var keys []string
		if err := b.ForEach([]byte("x/"), func(k, _ []byte) error { keys = append(keys, string(k)); return nil }); err != nil {
			return err
		}
		if !slices.Equal(keys, []string{"x/1", "x/2"}) {
			t.Errorf("x/ keys %v", keys)
		}
		inner, err := b.Bucket([]byte("inner"))
		if err != nil {
			return err
		}
		if string(inner.Get([]byte("k"))) != "deep" {
			t.Error("the inner bucket's value is lost")
		}
		if missing, err := b.Bucket([]byte("missing")); err != nil || missing.Get([]byte("k")) != nil {
			t.Errorf("a missing bucket: %v", err)
		}
		if err := b.Put([]byte("k"), nil); err == nil {
			t.Error("put in View")
		}
		return nil
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = kvs["b"].View(func(b api.Bucket) error {
		if b.Get([]byte("x/1")) != nil {
			t.Error("b sees a's keys")
		}
		return nil
	})
	_ = h
}

// TestKVApart checks the plugins' store is a database of its own in the
// data directory: a plugin writing to it holds up no write to the catalog.
func TestKVApart(t *testing.T) {
	w := newWorld(t)
	var kv api.KV
	start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) {
		kv = h.KV()
		return plugin.Hooks{}, nil
	}}))
	if _, err := os.Stat(filepath.Join(w.data, "plugins.db")); err != nil {
		t.Fatalf("no plugins.db in the data directory: %v", err)
	}

	writing, done := make(chan struct{}), make(chan struct{})
	go func() {
		_ = kv.Update(func(b api.Bucket) error {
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
