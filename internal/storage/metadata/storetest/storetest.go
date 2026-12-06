// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package storetest checks a metadata.Store keeps the Store contract, as
// BoltStore does: so that a Store of the tests' (the stub's, say) is no
// other store than the one sshtash runs with.
package storetest

import (
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Run runs the contract's tests on the stores open makes, a fresh, empty
// one for each.
func Run(t *testing.T, open func(t *testing.T) metadata.Store) {
	t.Run("Order", func(t *testing.T) { testOrder(t, open(t)) })
	t.Run("Page", func(t *testing.T) { testPage(t, open(t)) })
	t.Run("Filter", func(t *testing.T) { testFilter(t, open(t)) })
	t.Run("NoName", func(t *testing.T) { testNoName(t, open(t)) })
	t.Run("Path", func(t *testing.T) { testPath(t, open(t)) })
	t.Run("FoldCase", func(t *testing.T) { testFoldCase(t, open(t)) })
	t.Run("Modify", func(t *testing.T) { testModify(t, open(t)) })
	t.Run("Delete", func(t *testing.T) { testDelete(t, open(t)) })
}

// create adds repos to s, or fails t.
func create(t *testing.T, s metadata.Store, repos ...metadata.Repo) {
	t.Helper()
	for _, r := range repos {
		if err := s.Create(t.Context(), r); err != nil {
			t.Fatalf("Create(%s): %v", r.Name, err)
		}
	}
}

// names lists s as opts says, by name, or fails t.
func names(t *testing.T, s metadata.Store, opts metadata.ListOptions) string {
	t.Helper()
	repos, err := s.List(t.Context(), opts)
	if err != nil {
		t.Fatalf("List(%+v): %v", opts, err)
	}
	out := make([]string, len(repos))
	for i, r := range repos {
		out[i] = r.Name
	}
	return strings.Join(out, " ")
}

var (
	day   = time.Date(2026, 3, 1, 0, 0, 0, 0, time.UTC)
	early = time.Date(1960, 1, 1, 0, 0, 0, 0, time.UTC) // before 1970: as 1970
	epoch = time.Unix(0, 0)
)

// testOrder checks every order, each way: zero times last either way,
// those before 1970 as 1970, and ties by name the way the order goes.
func testOrder(t *testing.T, s metadata.Store) {
	create(t, s,
		metadata.Repo{Name: "b", Path: "b.git", Created: day, LastUpdate: day.Add(2 * time.Hour)},
		metadata.Repo{Name: "a", Path: "a.git", Created: day, LastUpdate: day.Add(time.Hour)},
		metadata.Repo{Name: "zero", Path: "z.git"},
		metadata.Repo{Name: "old", Path: "o.git", Created: early, LastUpdate: early},
		metadata.Repo{Name: "epoch", Path: "e.git", Created: epoch, LastUpdate: epoch},
		metadata.Repo{Name: "c", Path: "c.git", Created: day.Add(time.Hour), LastUpdate: day.Add(time.Hour)},
	)
	for _, c := range []struct {
		by   metadata.OrderBy
		dir  metadata.Direction
		want string
	}{
		{metadata.OrderByUpdate, metadata.DirDesc, "b c a old epoch zero"},
		{metadata.OrderByUpdate, metadata.DirAsc, "epoch old a c b zero"},
		{metadata.OrderByCreated, metadata.DirDesc, "c b a old epoch zero"},
		{metadata.OrderByCreated, metadata.DirAsc, "epoch old a b c zero"},
		{metadata.OrderByName, metadata.DirDesc, "zero old epoch c b a"},
		{metadata.OrderByName, metadata.DirAsc, "a b c epoch old zero"},
	} {
		if got := names(t, s, metadata.ListOptions{OrderBy: c.by, Direction: c.dir}); got != c.want {
			t.Errorf("order %d, direction %d: %s, want %s", c.by, c.dir, got, c.want)
		}
	}
}

// testPage checks offset and limit cut the ordered list, after it is
// filtered.
func testPage(t *testing.T, s metadata.Store) {
	for i := range 6 {
		create(t, s, metadata.Repo{Name: fmt.Sprintf("r%d", i), Path: fmt.Sprintf("%d.git", i), LastUpdate: day.Add(time.Duration(i) * time.Hour), Private: i == 2})
	}
	for _, c := range []struct {
		opts metadata.ListOptions
		want string
	}{
		{metadata.ListOptions{Limit: 2}, "r5 r4"},
		{metadata.ListOptions{Offset: 2, Limit: 2}, "r3 r2"},
		{metadata.ListOptions{Offset: 4}, "r1 r0"},
		{metadata.ListOptions{Offset: 6}, ""},
		{metadata.ListOptions{Offset: 99, Limit: 1}, ""},
		{metadata.ListOptions{Limit: -1}, "r5 r4 r3 r2 r1 r0"},
		{metadata.ListOptions{PublicOnly: true, Offset: 2, Limit: 2}, "r3 r1"},
	} {
		if got := names(t, s, c.opts); got != c.want {
			t.Errorf("%+v: %q, want %q", c.opts, got, c.want)
		}
	}
}

// testFilter checks a query keeps what matches it, in name or
// description, in any case, and PublicOnly what is public.
func testFilter(t *testing.T, s metadata.Store) {
	create(t, s,
		metadata.Repo{Name: "Alpha", Path: "a.git", LastUpdate: day.Add(3 * time.Hour)},
		metadata.Repo{Name: "beta", Path: "b.git", Description: "an ALPHA tool", LastUpdate: day.Add(2 * time.Hour)},
		metadata.Repo{Name: "gamma", Path: "g.git", LastUpdate: day.Add(time.Hour), Private: true},
	)
	for opts, want := range map[metadata.ListOptions]string{
		{Query: "alpha"}:                "Alpha beta",
		{Query: "MM"}:                   "gamma",
		{Query: "mm", PublicOnly: true}: "",
		{PublicOnly: true}:              "Alpha beta",
		{Query: "nothing"}:              "",
		{Query: "a", OrderBy: metadata.OrderByName, Direction: metadata.DirAsc}: "Alpha beta gamma",
	} {
		if got := names(t, s, opts); got != want {
			t.Errorf("%+v: %q, want %q", opts, got, want)
		}
	}
}

// testNoName checks a repository without a name is refused, made or
// renamed so.
func testNoName(t *testing.T, s metadata.Store) {
	if err := s.Create(t.Context(), metadata.Repo{Path: "x.git"}); err == nil {
		t.Error("created a repository with no name")
	}
	create(t, s, metadata.Repo{Name: "a", Path: "a.git"})
	if _, err := s.Modify(t.Context(), "a", func(r metadata.Repo) (metadata.Repo, error) { r.Name = ""; return r, nil }); err == nil {
		t.Error("renamed a repository to no name")
	}
	if got := names(t, s, metadata.ListOptions{}); got != "a" {
		t.Errorf("listed %q, want a alone", got)
	}
}

// testPath checks a repository is found by its path; two at one path, the
// one written last is, and once it goes, neither.
func testPath(t *testing.T, s metadata.Store) {
	ctx := t.Context()
	create(t, s, metadata.Repo{Name: "a", Path: "a.git"}, metadata.Repo{Name: "b", Path: "b.git"})
	if r, err := s.GetByPath(ctx, "b.git"); err != nil || r.Name != "b" {
		t.Errorf("GetByPath(b.git) = %+v, %v", r, err)
	}
	if _, err := s.GetByPath(ctx, "none.git"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("GetByPath(none.git): %v, want ErrNotFound", err)
	}
	create(t, s, metadata.Repo{Name: "c", Path: "a.git"})
	if r, err := s.GetByPath(ctx, "a.git"); err != nil || r.Name != "c" {
		t.Errorf("GetByPath(a.git), c written last at it: %+v, %v", r, err)
	}
	if err := s.Delete(ctx, "a", ""); err != nil {
		t.Fatal(err)
	}
	if r, err := s.GetByPath(ctx, "a.git"); err != nil || r.Name != "c" {
		t.Errorf("GetByPath(a.git), a gone: %+v, %v", r, err)
	}
	if err := s.Delete(ctx, "c", ""); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByPath(ctx, "a.git"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("GetByPath(a.git), both gone: %v", err)
	}
	// Moved, it is found at its new path alone.
	if _, err := s.Modify(ctx, "b", func(r metadata.Repo) (metadata.Repo, error) { r.Path = "moved.git"; return r, nil }); err != nil {
		t.Fatal(err)
	}
	if _, err := s.GetByPath(ctx, "b.git"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("GetByPath(b.git), moved: %v", err)
	}
	if r, err := s.GetByPath(ctx, "moved.git"); err != nil || r.Name != "b" {
		t.Errorf("GetByPath(moved.git) = %+v, %v", r, err)
	}
}

// testFoldCase checks a name is one in every case: found by any, and taken
// by any, but by the repository itself.
func testFoldCase(t *testing.T, s metadata.Store) {
	ctx := t.Context()
	create(t, s, metadata.Repo{Name: "Widget", Path: "w.git"}, metadata.Repo{Name: "other", Path: "o.git"})
	if r, err := s.Get(ctx, "WIDGET"); err != nil || r.Name != "Widget" {
		t.Errorf("Get(WIDGET) = %+v, %v", r, err)
	}
	if err := s.Create(ctx, metadata.Repo{Name: "widget", Path: "x.git"}); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("Create(widget): %v, want ErrExists", err)
	}
	rename := func(from, to string) error {
		_, err := s.Modify(ctx, from, func(r metadata.Repo) (metadata.Repo, error) { r.Name = to; return r, nil })
		return err
	}
	if err := rename("other", "WIDGET"); !errors.Is(err, metadata.ErrExists) {
		t.Errorf("renaming other to WIDGET: %v, want ErrExists", err)
	}
	if err := rename("widget", "widget"); err != nil {
		t.Errorf("renaming Widget to widget: %v", err)
	}
	if got := names(t, s, metadata.ListOptions{OrderBy: metadata.OrderByName, Direction: metadata.DirAsc}); got != "other widget" {
		t.Errorf("listed %q", got)
	}
}

// testModify checks Modify changes what it is given, and keeps the
// indexes in step; refused, it changes nothing.
func testModify(t *testing.T, s metadata.Store) {
	ctx := t.Context()
	create(t, s,
		metadata.Repo{Name: "a", Path: "a.git", LastUpdate: day},
		metadata.Repo{Name: "b", Path: "b.git", LastUpdate: day.Add(time.Hour)},
	)
	got, err := s.Modify(ctx, "a", func(r metadata.Repo) (metadata.Repo, error) {
		r.Name, r.LastUpdate, r.Description = "c", day.Add(2*time.Hour), "changed"
		return r, nil
	})
	if err != nil || got.Name != "c" || got.Description != "changed" || got.Path != "a.git" {
		t.Fatalf("Modify = %+v, %v", got, err)
	}
	if got := names(t, s, metadata.ListOptions{}); got != "c b" {
		t.Errorf("by update, after: %q, want c b", got)
	}
	if _, err := s.Get(ctx, "a"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Get(a), renamed: %v", err)
	}
	failed := errors.New("no")
	if _, err := s.Modify(ctx, "c", func(r metadata.Repo) (metadata.Repo, error) { r.Name = "d"; return r, failed }); !errors.Is(err, failed) {
		t.Errorf("Modify failing: %v", err)
	}
	if _, err := s.Modify(ctx, "missing", func(r metadata.Repo) (metadata.Repo, error) { return r, nil }); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Modify(missing): %v", err)
	}
	if got := names(t, s, metadata.ListOptions{OrderBy: metadata.OrderByName, Direction: metadata.DirAsc}); got != "b c" {
		t.Errorf("after the refusals: %q, want b c", got)
	}
}

// testDelete checks Delete removes what it names, in any case, if it is
// at the path asked, and nothing else.
func testDelete(t *testing.T, s metadata.Store) {
	ctx := t.Context()
	create(t, s, metadata.Repo{Name: "Proj", Path: "p.git"}, metadata.Repo{Name: "keep", Path: "k.git"})
	if err := s.Delete(ctx, "proj", "k.git"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Delete at another path: %v, want ErrNotFound", err)
	}
	if _, err := s.Get(ctx, "Proj"); err != nil {
		t.Errorf("deleted at another path: %v", err)
	}
	if err := s.Delete(ctx, "PROJ", "p.git"); err != nil {
		t.Errorf("Delete at its path: %v", err)
	}
	if err := s.Delete(ctx, "proj", ""); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("Delete again: %v, want ErrNotFound", err)
	}
	repos, err := s.List(ctx, metadata.ListOptions{})
	if err != nil || len(repos) != 1 || repos[0].Name != "keep" {
		t.Errorf("left %+v, %v", repos, err)
	}
	if _, err := s.GetByPath(ctx, "p.git"); !errors.Is(err, metadata.ErrNotFound) {
		t.Errorf("GetByPath of the deleted: %v", err)
	}
}
