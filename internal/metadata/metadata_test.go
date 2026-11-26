// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"context"
	"errors"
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

func (m *memStore) Put(_ context.Context, repo Repo) error {
	m.repos[repo.Name] = repo
	return nil
}

func (m *memStore) Delete(_ context.Context, name string) error {
	if _, ok := m.repos[name]; !ok {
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
		if got := r.Matches(q); got != want {
			t.Errorf("Matches(%q) = %v, want %v", q, got, want)
		}
	}
}
