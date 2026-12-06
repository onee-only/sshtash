// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package repos_test

import (
	"context"
	"errors"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-billy/v6/util"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
)

// setup is a Manager over a fresh bbolt catalog and an in-memory filesystem.
func setup(t *testing.T) (*repos.Manager, *metadata.Service, billy.Filesystem) {
	t.Helper()
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(store)
	fs := memfs.New()
	return repos.New(svc, git.NewPool(fs, 0)), svc, fs
}

// must is v, to be taken by a test, failing it if err is not nil.
func must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}

// exists reports whether anything is at rel in fs.
func exists(fs billy.Filesystem, rel string) bool {
	_, err := fs.Lstat(rel)
	return err == nil
}

// stored lists what is at the root of fs.
func stored(t *testing.T, fs billy.Filesystem) []string {
	t.Helper()
	entries, err := fs.ReadDir("")
	if err != nil {
		t.Fatal(err)
	}
	names := make([]string, len(entries))
	for i, e := range entries {
		names[i] = e.Name()
	}
	return names
}

// TestCreate checks that Create catalogs a repository and stores an empty
// one that opens, under a path of its own.
func TestCreate(t *testing.T) {
	m, svc, fs := setup(t)
	before := time.Now()
	repo, err := m.Create(t.Context(), repos.Change{Name: "team-project", Description: "A project.", Private: true})
	if err != nil {
		t.Fatalf("Create: %v", err)
	}
	if repo.Name != "team-project" || repo.Description != "A project." || !repo.Private {
		t.Errorf("Create = %+v", repo)
	}
	if repo.Created.Before(before) || repo.Created.After(time.Now()) || !repo.LastUpdate.Equal(repo.Created) {
		t.Errorf("Created %v, LastUpdate %v; want both now", repo.Created, repo.LastUpdate)
	}
	if strings.Contains(repo.Path, "project") || strings.Contains(repo.Path, "/") || !strings.HasSuffix(repo.Path, ".git") {
		t.Errorf("Path = %q, want an id of its own", repo.Path)
	}
	if got, err := svc.Get(t.Context(), "team-project"); err != nil || got.Path != repo.Path || !got.Private {
		t.Errorf("catalog has %+v, %v; want %+v", got, err, repo)
	}
	r, err := git.Open(fs, repo.Path)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	if _, err := r.HeadRef(t.Context()); !errors.Is(err, git.ErrNoHead) {
		t.Errorf("HeadRef err = %v, want an empty repository", err)
	}

	other, err := m.Create(t.Context(), repos.Change{Name: "other"})
	if err != nil {
		t.Fatalf("Create(other): %v", err)
	}
	if other.Private {
		t.Error("other is private")
	}
	if other.Path == repo.Path {
		t.Errorf("two repositories share the path %q", repo.Path)
	}
}

// TestCreateRefused checks that a name the catalog refuses, invalid or
// taken, leaves no storage behind.
func TestCreateRefused(t *testing.T) {
	m, _, fs := setup(t)
	if _, err := m.Create(t.Context(), repos.Change{Name: "taken"}); err != nil {
		t.Fatal(err)
	}
	for _, c := range []struct {
		name, desc string
		want       error
	}{
		{"taken", "", metadata.ErrExists},
		{"bad name", "", metadata.ErrInvalid},
		{"x.git", "", metadata.ErrInvalid},
		{"fine", "two\nlines", metadata.ErrInvalid},
	} {
		if _, err := m.Create(t.Context(), repos.Change{Name: c.name, Description: c.desc}); !errors.Is(err, c.want) {
			t.Errorf("Create(%q, %q) err = %v, want %v", c.name, c.desc, err, c.want)
		}
	}
	if got := stored(t, fs); len(got) != 1 {
		t.Errorf("stored %v, want only taken's storage", got)
	}
}

// racingStore is a Store whose Create finds the name taken, as when another
// session creates it between Manager's check and its write.
type racingStore struct{ metadata.Store }

func (racingStore) Create(context.Context, metadata.Repo) error { return metadata.ErrExists }

// TestCreateRace checks that the storage goes when the catalog refuses the
// name after Create made it.
func TestCreateRace(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	fs := memfs.New()
	m := repos.New(metadata.NewService(racingStore{store}), git.NewPool(fs, 0))
	if _, err := m.Create(t.Context(), repos.Change{Name: "raced"}); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("Create err = %v, want ErrExists", err)
	}
	if got := stored(t, fs); len(got) != 0 {
		t.Errorf("stored %v after the refusal, want nothing", got)
	}
}

// staleStore reads its repositories as they were: what a reader sees when
// another changes them after it read.
type staleStore struct {
	metadata.Store
	was metadata.Repo
}

func (s staleStore) Get(context.Context, string) (metadata.Repo, error) { return s.was, nil }

// TestUpdateKeepsTheRest checks Update changes what it is asked to, and
// keeps the rest as it is when the change is made, not as it was read: a
// push recorded meanwhile stays recorded.
func TestUpdateKeepsTheRest(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(store)
	pool := git.NewPool(memfs.New(), 0)
	was, err := repos.New(svc, pool).Create(t.Context(), repos.Change{Name: "proj"})
	if err != nil {
		t.Fatal(err)
	}
	pushed := was.LastUpdate.Add(time.Hour)
	if _, err := svc.Modify(t.Context(), "proj", func(r metadata.Repo) (metadata.Repo, error) {
		r.LastUpdate = pushed
		return r, nil
	}); err != nil {
		t.Fatal(err)
	}
	m := repos.New(metadata.NewService(staleStore{store, was}), pool)
	got, err := m.Update(t.Context(), "proj", repos.Change{Name: "proj", Description: "now", Private: true})
	if err != nil {
		t.Fatal(err)
	}
	if !got.LastUpdate.Equal(pushed) || got.Path != was.Path || !got.Private || got.Description != "now" {
		t.Errorf("Update = %+v; want the push kept, at %v", got, pushed)
	}
}

// TestUpdate checks that Update renames, redescribes and makes private in
// the catalog only, keeping the storage.
func TestUpdate(t *testing.T) {
	m, svc, fs := setup(t)
	repo, err := m.Create(t.Context(), repos.Change{Name: "old", Description: "before"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(t.Context(), repos.Change{Name: "taken"}); err != nil {
		t.Fatal(err)
	}

	got, err := m.Update(t.Context(), "old", repos.Change{Name: "team-new", Description: "after", Private: true})
	if err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got.Name != "team-new" || got.Description != "after" || !got.Private || got.Path != repo.Path || !got.Created.Equal(repo.Created) {
		t.Errorf("Update = %+v, want %+v renamed and redescribed", got, repo)
	}
	if _, err := svc.Get(t.Context(), "old"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Get(old) err = %v, want ErrNotFound", err)
	}
	if c, err := svc.Get(t.Context(), "team-new"); err != nil || c.Path != repo.Path || !c.Private {
		t.Errorf("catalog has %+v, %v", c, err)
	}
	if !exists(fs, repo.Path) {
		t.Error("the storage moved")
	}

	for _, c := range []struct {
		name   string
		change repos.Change
		want   error
	}{
		{"team-new", repos.Change{Name: "taken"}, metadata.ErrExists},
		{"team-new", repos.Change{Name: "bad name"}, metadata.ErrInvalid},
		{"missing", repos.Change{Name: "free"}, metadata.ErrNotFound},
	} {
		if _, err := m.Update(t.Context(), c.name, c.change); !errors.Is(err, c.want) {
			t.Errorf("Update(%q, %+v) err = %v, want %v", c.name, c.change, err, c.want)
		}
	}
	if c, err := svc.Get(t.Context(), "team-new"); err != nil || c.Description != "after" {
		t.Errorf("after refused updates the catalog has %+v, %v", c, err)
	}
}

// TestDelete checks that Delete removes the catalog entry and the storage,
// and leaves the other repositories alone.
func TestDelete(t *testing.T) {
	m, svc, fs := setup(t)
	gone, err := m.Create(t.Context(), repos.Change{Name: "gone"})
	if err != nil {
		t.Fatal(err)
	}
	kept, err := m.Create(t.Context(), repos.Change{Name: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(t.Context(), "gone"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if _, err := svc.Get(t.Context(), "gone"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Get(gone) err = %v, want ErrNotFound", err)
	}
	if exists(fs, gone.Path) || !exists(fs, kept.Path) {
		t.Errorf("stored %v, want only kept's storage", stored(t, fs))
	}
	if err := m.Delete(t.Context(), "gone"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Delete again err = %v, want ErrNotFound", err)
	}
	// The name is free again.
	if _, err := m.Create(t.Context(), repos.Change{Name: "gone"}); err != nil {
		t.Errorf("Create(gone) again: %v", err)
	}
}

// TestDeleteForgets checks a deleted repository's handle is let go of: a
// repository stored at its path after has a handle of its own, not sharing
// the deleted one's caches.
func TestDeleteForgets(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	pool := git.NewPool(memfs.New(), 0)
	m := repos.New(metadata.NewService(store), pool)
	m.SetIDs(func() string { return "same" })
	if repo, err := m.Create(t.Context(), repos.Change{Name: "gone"}); err != nil || repo.Path != "same.git" {
		t.Fatalf("Create(gone) = %+v, %v", repo, err)
	}
	old := must(pool.Open("same.git"))(t)
	if err := m.Delete(t.Context(), "gone"); err != nil {
		t.Fatal(err)
	}
	if repo, err := m.Create(t.Context(), repos.Change{Name: "new"}); err != nil || repo.Path != "same.git" {
		t.Fatalf("Create(new) = %+v, %v; want it at same.git", repo, err)
	}
	if must(pool.Open("same.git"))(t) == old {
		t.Error("the new repository is opened through the deleted one's handle")
	}
}

// stuckFS is a filesystem that removes nothing.
type stuckFS struct{ billy.Filesystem }

func (stuckFS) Remove(string) error { return errors.New("read-only") }

// TestDeleteStorageLeft checks that a repository whose storage cannot be
// removed still leaves the catalog, and that a path at the filesystem's root
// is never removed.
func TestDeleteStorageLeft(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(store)
	fs := memfs.New()
	repo, err := repos.New(svc, git.NewPool(fs, 0)).Create(t.Context(), repos.Change{Name: "stuck"})
	if err != nil {
		t.Fatal(err)
	}
	if err := repos.New(svc, git.NewPool(stuckFS{fs}, 0)).Delete(t.Context(), "stuck"); !errors.Is(err, repos.ErrStorageLeft) {
		t.Errorf("Delete err = %v, want ErrStorageLeft", err)
	}
	if _, err := svc.Get(t.Context(), "stuck"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Get(stuck) err = %v, want it out of the catalog", err)
	}
	if !exists(fs, repo.Path) {
		t.Error("the storage went")
	}

	if err := util.WriteFile(fs, "other/keep", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"", ".", "/", "a/.."} {
		if err := svc.Create(t.Context(), metadata.Repo{Name: "rooted", Path: p}); err != nil {
			t.Fatal(err)
		}
		if err := repos.New(svc, git.NewPool(fs, 0)).Delete(t.Context(), "rooted"); !errors.Is(err, repos.ErrStorageLeft) {
			t.Errorf("Delete at %q err = %v, want ErrStorageLeft", p, err)
		}
		if !exists(fs, "other/keep") || !exists(fs, repo.Path) {
			t.Fatalf("deleting a repository at %q removed the filesystem: %v", p, stored(t, fs))
		}
	}
}

// TestCreateIDTaken checks Create draws another id when its path is taken,
// never taking it over, and gives up after a few.
func TestCreateIDTaken(t *testing.T) {
	m, svc, fs := setup(t)
	ids := []string{"same", "same", "same", "other"}
	m.SetIDs(func() string { id := ids[0]; ids = ids[1:]; return id })
	first, err := m.Create(t.Context(), repos.Change{Name: "first"})
	if err != nil || first.Path != "same.git" {
		t.Fatalf("Create(first) = %+v, %v", first, err)
	}
	second, err := m.Create(t.Context(), repos.Change{Name: "second"})
	if err != nil || second.Path != "other.git" {
		t.Fatalf("Create(second) = %+v, %v; want the next free id", second, err)
	}

	draws := 0
	m.SetIDs(func() string { draws++; return "same" })
	if _, err := m.Create(t.Context(), repos.Change{Name: "third"}); !errors.Is(err, git.ErrExists) || draws != 3 {
		t.Errorf("Create(third) err = %v after %d ids, want git.ErrExists after 3", err, draws)
	}
	if _, err := svc.Get(t.Context(), "third"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("third was catalogued: %v", err)
	}
	if got, err := svc.Get(t.Context(), "first"); err != nil || got.Path != "same.git" || !exists(fs, "same.git/HEAD") {
		t.Errorf("first's repository was touched: %+v, %v", got, err)
	}
}

// TestOrphans checks the storage no repository is stored at is found, and
// left where it is, and that a repository stored deeper keeps what it is
// in.
func TestOrphans(t *testing.T) {
	m, svc, fs := setup(t)
	kept, err := m.Create(t.Context(), repos.Change{Name: "kept"})
	if err != nil {
		t.Fatal(err)
	}
	if err := svc.Create(t.Context(), metadata.Repo{Name: "deep", Path: "/team/deep.git"}); err != nil {
		t.Fatal(err)
	}
	for _, p := range []string{"left.git/HEAD", "zz/x", "team/deep.git/HEAD", "a-file"} {
		if err := util.WriteFile(fs, p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	got, err := m.Orphans(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, " ") != "a-file left.git zz" {
		t.Errorf("Orphans = %v, want a-file left.git zz", got)
	}
	if !exists(fs, "left.git/HEAD") || !exists(fs, kept.Path) {
		t.Error("something was removed")
	}
}

// TestChangedTold checks each repository made, updated or deleted is told
// of, by its path, as the catalog's change, and nothing that failed is.
func TestChangedTold(t *testing.T) {
	m, _, _ := setup(t)
	var told []string
	m = m.WithChanged(func(id string, what repos.Changes) {
		if what != repos.ChangedCatalog {
			t.Errorf("%s: told %v, not the catalog's", id, what)
		}
		told = append(told, id)
	})
	ctx := t.Context()
	r, err := m.Create(ctx, repos.Change{Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := m.Create(ctx, repos.Change{Name: "one"}); err == nil {
		t.Fatal("made twice")
	}
	if _, err := m.Update(ctx, "one", repos.Change{Name: "renamed", Private: true}); err != nil {
		t.Fatal(err)
	}
	if _, err := m.Update(ctx, "nope", repos.Change{Name: "x"}); err == nil {
		t.Fatal("updated a missing one")
	}
	if err := m.Delete(ctx, "renamed"); err != nil {
		t.Fatal(err)
	}
	if want := []string{r.Path, r.Path, r.Path}; !slices.Equal(told, want) {
		t.Errorf("told %v, want %v", told, want)
	}
}

// TestWrite checks a write has the repository to itself, records it
// changed, and is refused one deleted meanwhile, but not one renamed.
func TestWrite(t *testing.T) {
	m, svc, _ := setup(t)
	var told []string
	var whats []repos.Changes
	m = m.WithChanged(func(id string, what repos.Changes) { told, whats = append(told, id), append(whats, what) })
	ctx := t.Context()
	repo, err := m.Create(ctx, repos.Change{Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	told, whats = nil, nil
	if err := m.Write(ctx, repo, func(*git.Repository) (bool, error) { return false, nil }); err != nil || len(told) != 0 {
		t.Errorf("an unchanging write: %v, told %v", err, told)
	}
	before, err := svc.Get(ctx, "one")
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Write(ctx, repo, func(*git.Repository) (bool, error) { return true, errors.New("half") }); err == nil || len(told) != 1 || len(whats) != 1 {
		t.Errorf("a half write: %v, told %v", err, told)
	} else if whats[0] != repos.ChangedRefs {
		t.Errorf("a write told as %v, not its refs'", whats[0])
	}
	if after, err := svc.Get(ctx, "one"); err != nil || !after.LastUpdate.After(before.LastUpdate) {
		t.Errorf("LastUpdate %v, %v; was %v", after.LastUpdate, err, before.LastUpdate)
	}
	if _, err := m.Update(ctx, "one", repos.Change{Name: "two"}); err != nil {
		t.Fatal(err)
	}
	// Renamed before, and as it is written: written, and found to be
	// touched by its new name.
	before, err = svc.Get(ctx, "two")
	if err != nil {
		t.Fatal(err)
	}
	err = m.Write(ctx, repo, func(*git.Repository) (bool, error) {
		_, err := m.Update(ctx, "two", repos.Change{Name: "three"})
		return true, err
	})
	if err != nil {
		t.Errorf("a renamed repository: %v", err)
	}
	if after, err := svc.Get(ctx, "three"); err != nil || !after.LastUpdate.After(before.LastUpdate) {
		t.Errorf("a renamed repository: LastUpdate %v, %v; was %v", after.LastUpdate, err, before.LastUpdate)
	}
	if err := m.Delete(ctx, "three"); err != nil {
		t.Fatal(err)
	}
	called := false
	if err := m.Write(ctx, repo, func(*git.Repository) (bool, error) { called = true; return true, nil }); !errors.Is(err, metadata.ErrNotFound) || called {
		t.Errorf("a deleted repository: %v, written %v", err, called)
	}
}

// ctxStore is a catalog that does nothing for a context that is done.
type ctxStore struct{ metadata.Store }

func (s ctxStore) GetByPath(ctx context.Context, path string) (metadata.Repo, error) {
	if err := ctx.Err(); err != nil {
		return metadata.Repo{}, err
	}
	return s.Store.GetByPath(ctx, path)
}

func (s ctxStore) Modify(ctx context.Context, name string, change func(metadata.Repo) (metadata.Repo, error)) (metadata.Repo, error) {
	if err := ctx.Err(); err != nil {
		return metadata.Repo{}, err
	}
	return s.Store.Modify(ctx, name, change)
}

// TestWriteCutOff checks a write cut off as it goes, as when its client
// is, is recorded still, by a catalog that heeds the context too.
func TestWriteCutOff(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(ctxStore{store})
	m := repos.New(svc, git.NewPool(memfs.New(), 0))
	repo, err := m.Create(t.Context(), repos.Change{Name: "one"})
	if err != nil {
		t.Fatal(err)
	}
	cut, cancel := context.WithCancel(t.Context())
	err = m.Write(cut, repo, func(*git.Repository) (bool, error) { cancel(); return true, context.Canceled })
	if !errors.Is(err, context.Canceled) {
		t.Errorf("Write = %v, want it cut off", err)
	}
	if after, err := svc.Get(t.Context(), "one"); err != nil || !after.LastUpdate.After(repo.LastUpdate) {
		t.Errorf("LastUpdate %v, %v; was %v", after.LastUpdate, err, repo.LastUpdate)
	}
}

// gotStore is a catalog that tells got of each repository Get finds.
type gotStore struct {
	metadata.Store
	got func(name string)
}

func (s gotStore) Get(ctx context.Context, name string) (metadata.Repo, error) {
	r, err := s.Store.Get(ctx, name)
	if s.got != nil {
		s.got(name)
	}
	return r, err
}

// TestDeleteRenamedWhileWaiting checks a deletion that waits for a write
// deletes what has the name once it is done, and the storage of that, not
// of the repository that had the name as it began.
func TestDeleteRenamedWhileWaiting(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	looked := make(chan struct{})
	gs := &gotStore{Store: store}
	svc := metadata.NewService(gs)
	fs := memfs.New()
	m := repos.New(svc, git.NewPool(fs, 0))
	ctx := t.Context()
	a, err := m.Create(ctx, repos.Change{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	c, err := m.Create(ctx, repos.Change{Name: "c"})
	if err != nil {
		t.Fatal(err)
	}
	deleted := make(chan error, 1)
	err = m.Write(ctx, a, func(*git.Repository) (bool, error) {
		// Deleting "a" finds a, and waits for this write; as it waits, a
		// is renamed and c takes its name.
		var once sync.Once
		gs.got = func(string) { once.Do(func() { close(looked) }) }
		go func() { deleted <- m.Delete(ctx, "a") }()
		<-looked
		if _, err := m.Update(ctx, "a", repos.Change{Name: "b"}); err != nil {
			return false, err
		}
		_, err := m.Update(ctx, "c", repos.Change{Name: "a"})
		return false, err
	})
	if err != nil {
		t.Fatal(err)
	}
	if err := <-deleted; err != nil {
		t.Fatal(err)
	}
	if b, err := svc.Get(ctx, "b"); err != nil || b.Path != a.Path || !exists(fs, a.Path) {
		t.Errorf("the renamed one: %+v, %v, stored %v", b, err, exists(fs, a.Path))
	}
	if _, err := svc.Get(ctx, "a"); !errors.Is(err, metadata.ErrNotFound) || exists(fs, c.Path) {
		t.Errorf("the one named a since: %v, stored %v", err, exists(fs, c.Path))
	}
}

// renamingStore renames, as its first Delete starts, the repository being
// deleted away and another to its name: as a rename between Delete's
// check and its deletion would.
type renamingStore struct {
	metadata.Store
	once sync.Once
}

func (s *renamingStore) Delete(ctx context.Context, name, path string) error {
	s.once.Do(func() {
		rename := func(from, to string) {
			_, _ = s.Modify(ctx, from, func(r metadata.Repo) (metadata.Repo, error) { r.Name = to; return r, nil })
		}
		rename(name, "moved")
		rename("other", name)
	})
	return s.Store.Delete(ctx, name, path)
}

// TestDeleteRenamedAsDeleted checks a repository renamed as it is deleted,
// another taking its name, leaves the other in the catalog, and stored.
func TestDeleteRenamedAsDeleted(t *testing.T) {
	store, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = store.Close() })
	svc := metadata.NewService(&renamingStore{Store: store})
	fs := memfs.New()
	m := repos.New(svc, git.NewPool(fs, 0))
	ctx := t.Context()
	a, err := m.Create(ctx, repos.Change{Name: "a"})
	if err != nil {
		t.Fatal(err)
	}
	other, err := m.Create(ctx, repos.Change{Name: "other"})
	if err != nil {
		t.Fatal(err)
	}
	if err := m.Delete(ctx, "a"); err == nil {
		t.Error("deleted, renamed as it was")
	}
	if got, err := svc.Get(ctx, "a"); err != nil || got.Path != other.Path || !exists(fs, other.Path) {
		t.Errorf("the one named a since: %+v, %v, stored %v", got, err, exists(fs, other.Path))
	}
	if got, err := svc.Get(ctx, "moved"); err != nil || got.Path != a.Path || !exists(fs, a.Path) {
		t.Errorf("the one renamed: %+v, %v, stored %v", got, err, exists(fs, a.Path))
	}
}

// TestClose checks Close waits for the changes being made, of the Manager
// and its copies, and has none start after.
func TestClose(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		m, _, _ := setup(t)
		repo, err := m.Create(t.Context(), repos.Change{Name: "proj"})
		if err != nil {
			t.Fatal(err)
		}
		told := m.WithChanged(func(string, repos.Changes) {})
		writing, release := make(chan struct{}), make(chan struct{})
		wrote := make(chan error, 1)
		go func() {
			wrote <- told.Write(t.Context(), repo, func(*git.Repository) (bool, error) {
				close(writing)
				<-release
				return false, nil
			})
		}()
		<-writing
		closed := make(chan error, 1)
		go func() { closed <- m.Close(t.Context()) }()
		synctest.Wait()
		select {
		case err := <-closed:
			t.Fatalf("closed with a change being made: %v", err)
		default:
		}
		if _, err := told.Create(t.Context(), repos.Change{Name: "late"}); !errors.Is(err, repos.ErrClosed) {
			t.Errorf("a change after Close: %v", err)
		}
		close(release)
		if err := <-wrote; err != nil {
			t.Fatal(err)
		}
		if err := <-closed; err != nil {
			t.Errorf("Close: %v", err)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cancel()
		if err := (*repos.Manager)(nil).Close(ctx); err != nil {
			t.Errorf("a nil Manager: %v", err)
		}
	})
}
