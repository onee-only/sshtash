// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"errors"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"
)

// openTestStore opens a BoltStore in a throwaway temp directory and closes it
// on test cleanup.
func openTestStore(t testing.TB) *BoltStore {
	t.Helper()
	path := filepath.Join(t.TempDir(), "metadata.db")
	store, err := OpenBolt(path)
	if err != nil {
		t.Fatalf("OpenBolt: %v", err)
	}
	t.Cleanup(func() { _ = store.Close() })
	return store
}

func TestBoltCreateGet(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	want := Repo{
		Name:        "team/project",
		Path:        "team/project.git",
		Description: "the project",
		Created:     time.Date(2026, 1, 15, 0, 0, 0, 0, time.UTC),
		LastUpdate:  time.Date(2026, 5, 1, 0, 0, 0, 0, time.UTC),
	}
	if err := store.Create(ctx, want); err != nil {
		t.Fatalf("Create: %v", err)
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
	mustCreate(t, store, Repo{Name: "old", LastUpdate: old})
	mustCreate(t, store, Repo{Name: "recent", LastUpdate: recent})
	mustCreate(t, store, Repo{Name: "mid", LastUpdate: mid})
	// A repo with no update time must sort last.
	mustCreate(t, store, Repo{Name: "never"})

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
	mustCreate(t, store, Repo{Name: "old", Created: old, LastUpdate: recent})
	mustCreate(t, store, Repo{Name: "recent", Created: recent, LastUpdate: old})
	mustCreate(t, store, Repo{Name: "mid", Created: mid, LastUpdate: mid})
	mustCreate(t, store, Repo{Name: "never"})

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
		mustCreate(t, store, Repo{Name: name, LastUpdate: base.AddDate(0, 0, 4-i)})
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

// TestBoltListPublicOnly checks private repositories are left out before
// the listing is paginated, and kept otherwise.
func TestBoltListPublicOnly(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	base := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	for i, name := range []string{"a", "b", "c", "d", "e"} {
		mustCreate(t, store, Repo{Name: name, LastUpdate: base.AddDate(0, 0, 4-i), Private: name == "b" || name == "c"})
	}
	// Zero-time repositories are walked apart, to come last.
	mustCreate(t, store, Repo{Name: "z-public"})
	mustCreate(t, store, Repo{Name: "z-private", Private: true})

	for _, order := range []OrderBy{OrderByUpdate, OrderByName} {
		all, err := store.List(ctx, ListOptions{OrderBy: order, PublicOnly: true})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if order == OrderByUpdate {
			assertOrder(t, all, "a", "d", "e", "z-public")
		} else {
			assertOrder(t, all, "z-public", "e", "d", "a")
		}
	}
	page, err := store.List(ctx, ListOptions{PublicOnly: true, Offset: 1, Limit: 1})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertOrder(t, page, "d")
	everything, err := store.List(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(everything) != 7 {
		t.Errorf("listed %d repositories without PublicOnly, want all 7", len(everything))
	}
	if got, err := store.Get(ctx, "b"); err != nil || !got.Private {
		t.Errorf("Get(b) = %+v, %v; want it private", got, err)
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

func TestBoltUpdateMovesIndex(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()

	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 12, 1, 0, 0, 0, 0, time.UTC)

	mustCreate(t, store, Repo{Name: "a", LastUpdate: t2})
	mustCreate(t, store, Repo{Name: "b", LastUpdate: t1})

	// b starts behind a; bump b to the newest time and it should move ahead.
	if err := replace(ctx, store, "b", Repo{Name: "b", LastUpdate: t2.AddDate(0, 0, 1)}); err != nil {
		t.Fatalf("Update: %v", err)
	}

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

	mustCreate(t, store, Repo{Name: "a", LastUpdate: time.Now()})
	mustCreate(t, store, Repo{Name: "b", LastUpdate: time.Now()})

	if err := store.Delete(ctx, "a", ""); err != nil {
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

	if err := store.Delete(ctx, "missing", ""); !errors.Is(err, ErrNotFound) {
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
	mustCreate(t, store, Repo{Name: "a", Path: "a.git", LastUpdate: time.Now()})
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

func mustCreate(t testing.TB, store *BoltStore, r Repo) {
	t.Helper()
	if err := store.Create(context.Background(), r); err != nil {
		t.Fatalf("Create(%s): %v", r.Name, err)
	}
}

func TestBoltCreateExists(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	mustCreate(t, store, Repo{Name: "a", Description: "first"})
	if err := store.Create(ctx, Repo{Name: "a", Description: "second"}); !errors.Is(err, ErrExists) {
		t.Fatalf("Create(a) again err = %v, want ErrExists", err)
	}
	if got, _ := store.Get(ctx, "a"); got.Description != "first" {
		t.Errorf("Description = %q after a refused Create, want first", got.Description)
	}
	if err := store.Create(ctx, Repo{}); err == nil {
		t.Error("Create of a nameless repository succeeded")
	}
}

// TestBoltUpdateRenames checks that a rename moves the record and both index
// entries to the new name, and that refused updates change nothing.
func TestBoltUpdateRenames(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	t1 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	t2 := time.Date(2026, 6, 1, 0, 0, 0, 0, time.UTC)
	mustCreate(t, store, Repo{Name: "a", Path: "id-a", Created: t1, LastUpdate: t1})
	mustCreate(t, store, Repo{Name: "b", Path: "id-b", Created: t2, LastUpdate: t2})

	if err := replace(ctx, store, "a", Repo{Name: "c", Path: "id-a", Description: "renamed", Created: t1, LastUpdate: t1}); err != nil {
		t.Fatalf("Update(a → c): %v", err)
	}
	if _, err := store.Get(ctx, "a"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(a) after the rename err = %v, want ErrNotFound", err)
	}
	if got, err := store.Get(ctx, "c"); err != nil || got.Path != "id-a" || got.Description != "renamed" {
		t.Errorf("Get(c) = %+v, %v; want the renamed record", got, err)
	}
	for _, by := range []OrderBy{OrderByUpdate, OrderByCreated, OrderByName} {
		repos, err := store.List(ctx, ListOptions{OrderBy: by, Direction: DirAsc})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		if by == OrderByName {
			assertOrder(t, repos, "b", "c")
		} else {
			assertOrder(t, repos, "c", "b")
		}
	}

	if err := replace(ctx, store, "c", Repo{Name: "b"}); !errors.Is(err, ErrExists) {
		t.Errorf("Update(c → b) err = %v, want ErrExists", err)
	}
	if err := replace(ctx, store, "missing", Repo{Name: "d"}); !errors.Is(err, ErrNotFound) {
		t.Errorf("Update(missing) err = %v, want ErrNotFound", err)
	}
	if err := replace(ctx, store, "c", Repo{}); err == nil {
		t.Error("Update to no name succeeded")
	}
	if got, _ := store.Get(ctx, "c"); got.Description != "renamed" {
		t.Errorf("c = %+v after refused updates, want it unchanged", got)
	}
	if got, _ := store.Get(ctx, "b"); got.Path != "id-b" {
		t.Errorf("b = %+v after refused updates, want it unchanged", got)
	}
	if _, err := store.Get(ctx, "d"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(d) err = %v, want ErrNotFound", err)
	}

	// The old name's index entries went with it: a new repository under that
	// name is listed once, in its own place.
	mustCreate(t, store, Repo{Name: "a", Created: t2.AddDate(0, 0, 1), LastUpdate: t2.AddDate(0, 0, 1)})
	for _, by := range []OrderBy{OrderByUpdate, OrderByCreated} {
		repos, err := store.List(ctx, ListOptions{OrderBy: by, Direction: DirAsc})
		if err != nil {
			t.Fatalf("List: %v", err)
		}
		assertOrder(t, repos, "c", "b", "a")
	}
	if err := store.Delete(ctx, "a", ""); err != nil {
		t.Fatalf("Delete(a): %v", err)
	}

	// Updating in place keeps the name and moves the index entries.
	if err := replace(ctx, store, "c", Repo{Name: "c", Path: "id-a", LastUpdate: t2.AddDate(0, 0, 1)}); err != nil {
		t.Fatalf("Update(c): %v", err)
	}
	repos, err := store.List(ctx, ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	assertOrder(t, repos, "c", "b")
}

// replace has s modify the repository named name to be r, whatever it was.
func replace(ctx context.Context, s Store, name string, r Repo) error {
	_, err := s.Modify(ctx, name, func(Repo) (Repo, error) { return r, nil })
	return err
}

// TestBoltModifyAtOnce checks each change is given the repository as the
// change before left it: changes made at once are none of them lost. And
// that a change that fails changes nothing, and what the change returns
// is what is kept.
func TestBoltModifyAtOnce(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	mustCreate(t, store, Repo{Name: "a", Path: "id-a", Description: "0"})

	const n = 40
	var wg sync.WaitGroup
	for range n {
		wg.Go(func() {
			_, err := store.Modify(ctx, "a", func(r Repo) (Repo, error) {
				count, _ := strconv.Atoi(r.Description)
				r.Description = strconv.Itoa(count + 1)
				return r, nil
			})
			if err != nil {
				t.Error(err)
			}
		})
	}
	wg.Wait()
	if got, _ := store.Get(ctx, "a"); got.Description != strconv.Itoa(n) {
		t.Errorf("after %d changes, %q", n, got.Description)
	}

	refused := errors.New("refused")
	if _, err := store.Modify(ctx, "a", func(r Repo) (Repo, error) {
		r.Description = "changed"
		return r, refused
	}); !errors.Is(err, refused) {
		t.Errorf("Modify = %v, want the change's error", err)
	}
	if got, _ := store.Get(ctx, "a"); got.Description != strconv.Itoa(n) {
		t.Errorf("a failed change was kept: %q", got.Description)
	}
	got, err := store.Modify(ctx, "a", func(r Repo) (Repo, error) {
		r.Private = true
		return r, nil
	})
	if err != nil || !got.Private || got.Path != "id-a" {
		t.Errorf("Modify = %+v, %v; want what it became", got, err)
	}
}

// TestBoltListBefore1970 checks a time before 1970 sorts as the oldest,
// not as later than every other.
func TestBoltListBefore1970(t *testing.T) {
	store := openTestStore(t)
	mustCreate(t, store, Repo{Name: "ancient", LastUpdate: time.Date(1969, 7, 20, 0, 0, 0, 0, time.UTC)})
	mustCreate(t, store, Repo{Name: "recent", LastUpdate: time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)})
	mustCreate(t, store, Repo{Name: "never"})
	for dir, want := range map[Direction][]string{DirDesc: {"recent", "ancient", "never"}, DirAsc: {"ancient", "recent", "never"}} {
		repos, err := store.List(context.Background(), ListOptions{Direction: dir})
		if err != nil {
			t.Fatal(err)
		}
		assertOrder(t, repos, want...)
	}
}

// TestBoltGetByPath checks a repository is found by its path, as it is
// renamed, and not once it is deleted.
func TestBoltGetByPath(t *testing.T) {
	ctx := context.Background()
	store := openTestStore(t)
	mustCreate(t, store, Repo{Name: "a", Path: "x.git"})
	mustCreate(t, store, Repo{Name: "b", Path: "y.git"})
	if r, err := store.GetByPath(ctx, "x.git"); err != nil || r.Name != "a" {
		t.Errorf("GetByPath = %+v, %v", r, err)
	}
	if _, err := store.Modify(ctx, "a", func(r Repo) (Repo, error) { r.Name = "renamed"; return r, nil }); err != nil {
		t.Fatal(err)
	}
	if r, err := store.GetByPath(ctx, "x.git"); err != nil || r.Name != "renamed" {
		t.Errorf("after a rename: %+v, %v", r, err)
	}
	if err := store.Delete(ctx, "renamed", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := store.GetByPath(ctx, "x.git"); !errors.Is(err, ErrNotFound) {
		t.Errorf("after a delete: %v", err)
	}
	_ = store.db.View(func(tx *bolt.Tx) error {
		if n := tx.Bucket(bucketByPath).Stats().KeyN; n != 1 {
			t.Errorf("the path index has %d keys, want the one left", n)
		}
		return nil
	})
	if r, err := store.GetByPath(ctx, "y.git"); err != nil || r.Name != "b" {
		t.Errorf("the other: %+v, %v", r, err)
	}
}

// TestBoltIndexesMade checks a database from before the path and folded
// indexes has them made as it opens.
func TestBoltIndexesMade(t *testing.T) {
	path := filepath.Join(t.TempDir(), "metadata.db")
	store, err := OpenBolt(path)
	if err != nil {
		t.Fatal(err)
	}
	mustCreate(t, store, Repo{Name: "a", Path: "x.git"})
	err = store.db.Update(func(tx *bolt.Tx) error {
		if err := tx.DeleteBucket(bucketByPath); err != nil {
			return err
		}
		return tx.DeleteBucket(bucketByFolded)
	})
	if err != nil {
		t.Fatal(err)
	}
	_ = store.Close()
	store, err = OpenBolt(path)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = store.Close() }()
	if r, err := store.GetByPath(context.Background(), "x.git"); err != nil || r.Name != "a" {
		t.Errorf("GetByPath = %+v, %v", r, err)
	}
	if r, err := store.Get(context.Background(), "A"); err != nil || r.Name != "a" {
		t.Errorf("Get(A) = %+v, %v", r, err)
	}
}

// TestBoltNamesFoldCase checks a name is one in every case: a repository is
// found by it in another case, and no other may take it so; but where an
// older sshtash let two differ in case alone, each is found only as it is
// written.
func TestBoltNamesFoldCase(t *testing.T) {
	store := openTestStore(t)
	ctx := context.Background()
	if err := store.Create(ctx, Repo{Name: "Widget", Path: "w.git"}); err != nil {
		t.Fatal(err)
	}
	if got, err := store.Get(ctx, "wIDGET"); err != nil || got.Name != "Widget" {
		t.Errorf("Get(wIDGET) = %+v, %v; want Widget", got, err)
	}
	if err := store.Create(ctx, Repo{Name: "widget", Path: "w2.git"}); !errors.Is(err, ErrExists) {
		t.Errorf("Create(widget) err = %v, want ErrExists", err)
	}
	if err := store.Create(ctx, Repo{Name: "other", Path: "o.git"}); err != nil {
		t.Fatal(err)
	}
	rename := func(to string) func(Repo) (Repo, error) {
		return func(r Repo) (Repo, error) { r.Name = to; return r, nil }
	}
	if _, err := store.Modify(ctx, "other", rename("WIDGET")); !errors.Is(err, ErrExists) {
		t.Errorf("renaming other to WIDGET err = %v, want ErrExists", err)
	}
	// Its own name in another case is its to take.
	if got, err := store.Modify(ctx, "widget", rename("widget")); err != nil || got.Name != "widget" {
		t.Errorf("renaming Widget to widget = %+v, %v", got, err)
	}
	if err := store.Delete(ctx, "OTHER", ""); err != nil {
		t.Errorf("Delete(OTHER): %v", err)
	}

	// Two an older sshtash let in.
	err := store.db.Update(func(tx *bolt.Tx) error {
		if err := put(tx, Repo{Name: "Twin", Path: "t1.git"}); err != nil {
			return err
		}
		return put(tx, Repo{Name: "twin", Path: "t2.git"})
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range []string{"Twin", "twin"} {
		if got, err := store.Get(ctx, name); err != nil || got.Name != name {
			t.Errorf("Get(%s) = %+v, %v", name, got, err)
		}
	}
	if _, err := store.Get(ctx, "TWIN"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Get(TWIN) err = %v, want ErrNotFound: it could be either", err)
	}
}
