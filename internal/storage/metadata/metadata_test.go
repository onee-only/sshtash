// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"errors"
	"slices"
	"sort"
	"testing"
	"time"
)

// memStore is an in-memory Store used to exercise the Service's delegation
// until a database-backed implementation exists.
type memStore struct {
	repos map[string]Repo
}

func newMemStore(repos ...Repo) *memStore {
	m := &memStore{repos: make(map[string]Repo, len(repos))}
	for _, r := range repos {
		m.repos[r.Name] = r
	}
	return m
}

func (m *memStore) List(_ context.Context, opts ListOptions) ([]Repo, error) {
	out := make([]Repo, 0, len(m.repos))
	for _, r := range m.repos {
		out = append(out, r)
	}

	keyOf := func(r Repo) time.Time { return r.LastUpdate }
	if opts.OrderBy == OrderByCreated {
		keyOf = func(r Repo) time.Time { return r.Created }
	}
	sort.SliceStable(out, func(i, j int) bool {
		ti, tj := keyOf(out[i]), keyOf(out[j])
		// Most recent first; zero times sort last; ties broken by name.
		zi, zj := ti.IsZero(), tj.IsZero()
		if zi != zj {
			return zj
		}
		if !ti.Equal(tj) {
			return ti.After(tj)
		}
		return out[i].Name < out[j].Name
	})

	if opts.Offset > 0 {
		if opts.Offset >= len(out) {
			return nil, nil
		}
		out = out[opts.Offset:]
	}
	if opts.Limit > 0 && opts.Limit < len(out) {
		out = out[:opts.Limit]
	}
	return out, nil
}

func (m *memStore) Get(_ context.Context, name string) (Repo, error) {
	r, ok := m.repos[name]
	if !ok {
		return Repo{}, ErrNotFound
	}
	return r, nil
}

func (m *memStore) GetByPath(_ context.Context, path string) (Repo, error) {
	for _, r := range m.repos {
		if r.Path == path {
			return r, nil
		}
	}
	return Repo{}, ErrNotFound
}

func (m *memStore) Create(_ context.Context, repo Repo) error {
	if _, ok := m.repos[repo.Name]; ok {
		return ErrExists
	}
	m.repos[repo.Name] = repo
	return nil
}

func (m *memStore) Modify(_ context.Context, name string, change func(Repo) (Repo, error)) (Repo, error) {
	prev, ok := m.repos[name]
	if !ok {
		return Repo{}, ErrNotFound
	}
	repo, err := change(prev)
	if err != nil {
		return Repo{}, err
	}
	if _, ok := m.repos[repo.Name]; ok && repo.Name != name {
		return Repo{}, ErrExists
	}
	delete(m.repos, name)
	m.repos[repo.Name] = repo
	return repo, nil
}

func (m *memStore) Delete(_ context.Context, name, path string) error {
	if r, ok := m.repos[name]; !ok || (path != "" && r.Path != path) {
		return ErrNotFound
	}
	delete(m.repos, name)
	return nil
}

func TestServiceListDelegatesToStore(t *testing.T) {
	store := newMemStore(
		Repo{Name: "alpha", Path: "alpha"},
		Repo{Name: "team/beta", Path: "team/beta.git"},
	)
	svc := NewService(store)

	repos, err := svc.List(context.Background(), ListOptions{})
	if err != nil {
		t.Fatalf("List: %v", err)
	}
	if len(repos) != 2 {
		t.Fatalf("got %d repos, want 2", len(repos))
	}
}

func TestServiceGet(t *testing.T) {
	store := newMemStore(Repo{Name: "alpha", Path: "alpha", Description: "the alpha repo"})
	svc := NewService(store)

	got, err := svc.Get(context.Background(), "alpha")
	if err != nil {
		t.Fatalf("Get: %v", err)
	}
	if got.Path != "alpha" {
		t.Errorf("Path = %q, want %q", got.Path, "alpha")
	}
	if got.Description != "the alpha repo" {
		t.Errorf("Description = %q, want %q", got.Description, "the alpha repo")
	}

	if _, err := svc.Get(context.Background(), "missing"); !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// TestServiceVisible checks a private repository does not exist to anyone
// but the admin, and a public one exists to all.
func TestServiceVisible(t *testing.T) {
	svc := NewService(newMemStore(Repo{Name: "open", Path: "open"}, Repo{Name: "shut", Path: "shut", Private: true}))
	for _, c := range []struct {
		name  string
		admin bool
		found bool
	}{{"open", false, true}, {"open", true, true}, {"shut", false, false}, {"shut", true, true}, {"missing", true, false}} {
		got, err := svc.Visible(t.Context(), c.name, c.admin)
		if c.found != (err == nil) || c.found && got.Path != c.name || !c.found && (!errors.Is(err, ErrNotFound) || got.Path != "") {
			t.Errorf("Visible(%q, admin %v) = %+v, %v; want found %v", c.name, c.admin, got, err, c.found)
		}
	}
}

// TestServiceWrites checks that the Service creates, updates and deletes
// through the Store, refusing invalid names and descriptions before the
// Store sees them.
func TestServiceWrites(t *testing.T) {
	ctx := context.Background()
	store := newMemStore(Repo{Name: "alpha"})
	svc := NewService(store)

	if err := svc.Create(ctx, Repo{Name: "team-beta", Description: "beta"}); err != nil {
		t.Fatalf("Create: %v", err)
	}
	if err := svc.Create(ctx, Repo{Name: "alpha"}); !errors.Is(err, ErrExists) {
		t.Errorf("Create(alpha) err = %v, want ErrExists", err)
	}
	for _, r := range []Repo{{Name: "bad name"}, {Name: "gamma", Description: "two\nlines"}} {
		if err := svc.Create(ctx, r); !errors.Is(err, ErrInvalid) {
			t.Errorf("Create(%+v) err = %v, want ErrInvalid", r, err)
		}
		if _, err := svc.Modify(ctx, "alpha", func(Repo) (Repo, error) { return r, nil }); !errors.Is(err, ErrInvalid) {
			t.Errorf("Update(alpha, %+v) err = %v, want ErrInvalid", r, err)
		}
	}
	if _, ok := store.repos["gamma"]; ok || len(store.repos) != 2 {
		t.Errorf("an invalid write reached the store: %v", store.repos)
	}

	if _, err := svc.Modify(ctx, "team-beta", func(Repo) (Repo, error) { return Repo{Name: "team-gamma", Description: "renamed"}, nil }); err != nil {
		t.Fatalf("Update: %v", err)
	}
	if got, err := svc.Get(ctx, "team-gamma"); err != nil || got.Description != "renamed" {
		t.Errorf("Get(team-gamma) = %+v, %v", got, err)
	}
	if err := svc.Delete(ctx, "team-gamma"); err != nil {
		t.Fatalf("Delete: %v", err)
	}
	if err := svc.Delete(ctx, "team-gamma"); !errors.Is(err, ErrNotFound) {
		t.Errorf("Delete again err = %v, want ErrNotFound", err)
	}
}

// TestServiceKeepsOldNames checks a name an older sshtash took, which no
// new repository may have, stays as its description changes, but is not
// taken anew.
func TestServiceKeepsOldNames(t *testing.T) {
	ctx := context.Background()
	store := newMemStore(Repo{Name: "git-old"})
	svc := NewService(store)
	if _, err := svc.Modify(ctx, "git-old", func(r Repo) (Repo, error) { r.Description = "kept"; return r, nil }); err != nil {
		t.Errorf("redescribing git-old: %v", err)
	}
	if _, err := svc.Modify(ctx, "git-old", func(r Repo) (Repo, error) { r.Name = "git-new"; return r, nil }); !errors.Is(err, ErrInvalid) {
		t.Errorf("renaming git-old to git-new err = %v, want ErrInvalid", err)
	}
	if err := svc.Create(ctx, Repo{Name: "git-new"}); !errors.Is(err, ErrInvalid) {
		t.Errorf("Create(git-new) err = %v, want ErrInvalid", err)
	}
}

func TestServiceMisnamed(t *testing.T) {
	svc := NewService(newMemStore(
		Repo{Name: "fine"}, Repo{Name: "git-x"}, Repo{Name: "Twin"}, Repo{Name: "twin"},
		Repo{Name: "TWIN"}, Repo{Name: "a"}, Repo{Name: "A"},
	))
	invalid, clashing, err := svc.Misnamed(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(invalid, []string{"git-x"}) {
		t.Errorf("invalid = %v, want [git-x]", invalid)
	}
	want := [][]string{{"A", "a"}, {"TWIN", "Twin", "twin"}}
	if !slices.EqualFunc(clashing, want, slices.Equal) {
		t.Errorf("clashing = %v, want %v", clashing, want)
	}
}

func TestRepoMatches(t *testing.T) {
	r := Repo{Name: "team/Widget", Description: "A tool for Gadgets"}
	cases := map[string]bool{
		"":        true,
		"widget":  true, // name, case-insensitive
		"GADGET":  true, // description
		"m/w":     true,
		"doohick": false,
	}
	for q, want := range cases {
		if got := matches(r, q); got != want {
			t.Errorf("matches(%q) = %v, want %v", q, got, want)
		}
	}
}
