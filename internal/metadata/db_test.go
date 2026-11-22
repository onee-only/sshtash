// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"errors"
	"path/filepath"
	"testing"
	"time"
)

// openTestStore opens a BoltStore in a throwaway temp directory and closes it
// on test cleanup.
func openTestStore(t *testing.T) *BoltStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metadata.db")
	store, err := OpenBolt(path)
	if err != nil {
		t.Fatalf("OpenBolt: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestBoltPutGet(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	want := Repo{
		Name:        "team/project",
		Path:        "team/project.git",
		Description: "the project",
		Created:     time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		LastUpdate:  time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := store.Put(ctx, want); err != nil {
		t.Fatalf("Put: %v", err)
	}

	got, err := store.Get(ctx, "team/project")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Path != want.Path || got.Description != want.Description {
		t.Errorf("Get = %+v, want %+v", got, want)
	}
	if !got.LastUpdate.Equal(want.LastUpdate) {
		t.Errorf("LastUpdate = %v, want %v", got.LastUpdate, want.LastUpdate)
	}
	if !got.Created.Equal(want.Created) {
		t.Errorf("Created = %v, want %v", got.Created, want.Created)
	}

	if _, err := store.Get(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Get(missing) err = %v, want ErrNotFound", err)
	}
}

func TestBoltListOrdersByUpdateDescending(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	recent := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	// Insert out of order to prove the index, not insertion order, sorts.
	mustPut(t, store, Repo{Name: "old", LastUpdate: old})
	mustPut(t, store, Repo{Name: "recent", LastUpdate: recent})
	mustPut(t, store, Repo{Name: "mid", LastUpdate: mid})
	// A repo with no update time must sort last.
	mustPut(t, store, Repo{Name: "never"})

	repos, err := store.List(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	assertOrder(t, repos, "recent", "mid", "old", "never")
}

func TestBoltListOrdersByCreatedDescending(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	old := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	mid := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	recent := time.Date(2026, 9, 1, 0, 0, 0, 0, time.UTC)

	// Created and LastUpdate deliberately run in opposite directions so the
	// created ordering cannot accidentally match the update ordering.
	mustPut(t, store, Repo{Name: "old", Created: old, LastUpdate: recent})
	mustPut(t, store, Repo{Name: "recent", Created: recent, LastUpdate: old})
	mustPut(t, store, Repo{Name: "mid", Created: mid, LastUpdate: mid})
	mustPut(t, store, Repo{Name: "never"})

	byCreated, err := store.List(ctx, ListOptions{OrderBy: OrderByCreated})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertOrder(t, byCreated, "recent", "mid", "old", "never")

	byUpdate, err := store.List(ctx, ListOptions{OrderBy: OrderByUpdate})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertOrder(t, byUpdate, "old", "mid", "recent", "never")
}

func TestBoltListOffsetLimit(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		// a is newest, e is oldest.
		mustPut(t, store, Repo{Name: name, LastUpdate: base.AddDate(0, 0, 4-i)})
	}

	// Newest-first order is a,b,c,d,e; skip 1, take 2 -> b,c.
	page, err := store.List(ctx, ListOptions{Offset: 1, Limit: 2})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertOrder(t, page, "b", "c")

	// An offset past the end yields nothing, not an error.
	empty, err := store.List(ctx, ListOptions{Offset: 10})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(empty) != 0 {
		t.Fatalf("got %d repos, want 0", len(empty))
	}
}

func assertOrder(t *testing.T, repos []Repo, want ...string) {
	t.Helper()
	got := make([]string, len(repos))
	for i, r := range repos {
		got[i] = r.Name
	}
	if len(got) != len(want) {
		t.Fatalf("order = %v, want %v", got, want)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("order = %v, want %v", got, want)
		}
	}
}

func TestBoltPutUpdatesIndex(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	mustPut(t, store, Repo{Name: "a", LastUpdate: t2})
	mustPut(t, store, Repo{Name: "b", LastUpdate: t1})

	// b starts behind a; bump b to the newest time and it should move ahead.
	mustPut(t, store, Repo{Name: "b", LastUpdate: t2.AddDate(0, 0, 1)})

	repos, err := store.List(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repos, want 2", len(repos))
	}
	if repos[0].Name != "b" {
		t.Errorf("first = %q, want b after bumping its update time", repos[0].Name)
	}

	// The old index entry for b must be gone: exactly two repos, no duplicate.
	seen := map[string]int{}
	for _, r := range repos {
		seen[r.Name]++
	}
	if seen["b"] != 1 {
		t.Errorf("b appears %d times, want 1 (stale index entry left behind)", seen["b"])
	}
}

func TestBoltDelete(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	mustPut(t, store, Repo{Name: "a", LastUpdate: time.Now()})
	mustPut(t, store, Repo{Name: "b", LastUpdate: time.Now()})

	if err := store.Delete(ctx, "a"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := store.Get(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(a) after delete err = %v, want ErrNotFound", err)
	}

	repos, err := store.List(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(repos) != 1 || repos[0].Name != "b" {
		t.Fatalf("List after delete = %+v, want only b", repos)
	}

	if err := store.Delete(ctx, "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("Delete(missing) err = %v, want ErrNotFound", err)
	}
}

func TestBoltPersistsAcrossReopen(t *testing.T) {
	ctx := context.Background()
	path := filepath.Join(t.TempDir(), "metadata.db")

	store, err := OpenBolt(path)
	if err != nil {
		t.Fatalf("OpenBolt: %v", err)
	}
	mustPut(t, store, Repo{Name: "a", Path: "a.git", LastUpdate: time.Now()})
	if err := store.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenBolt(path)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	t.Cleanup(func() { _ = reopened.Close() })

	got, err := reopened.Get(ctx, "a")
	if err != nil {
		t.Fatalf("Get after reopen: %v", err)
	}
	if got.Path != "a.git" {
		t.Errorf("Path = %q, want a.git", got.Path)
	}
}

func mustPut(t *testing.T, store *BoltStore, r Repo) {
	t.Helper()
	if err := store.Put(context.Background(), r); err != nil {
		t.Fatalf("Put(%s): %v", r.Name, err)
	}
}
