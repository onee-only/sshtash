// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package stub

import (
	"context"
	"sort"
	"sync"
	"time"

	"github.com/onee-only/sshtash/internal/metadata"
)

// memStore is an in-memory metadata.Store used by the stub. It mirrors the
// ordering and pagination semantics of the real BoltStore (most-recent-first,
// zero times last, ties broken by name) so the stub behaves like production.
type memStore struct {
	mu    sync.RWMutex
	repos map[string]metadata.Repo
}

var _ metadata.Store = (*memStore)(nil)

func newMemStore() *memStore {
	return &memStore{repos: make(map[string]metadata.Repo)}
}

func (m *memStore) List(ctx context.Context, opts metadata.ListOptions) ([]metadata.Repo, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	m.mu.RLock()
	out := make([]metadata.Repo, 0, len(m.repos))
	for _, r := range m.repos {
		if opts.Keeps(r) {
			out = append(out, r)
		}
	}
	m.mu.RUnlock()

	asc := opts.Direction == metadata.DirAsc

	if opts.OrderBy == metadata.OrderByName {
		sort.SliceStable(out, func(i, j int) bool {
			if asc {
				return out[i].Name < out[j].Name
			}
			return out[i].Name > out[j].Name
		})
	} else {
		keyOf := func(r metadata.Repo) time.Time { return sortTime(r.LastUpdate) }
		if opts.OrderBy == metadata.OrderByCreated {
			keyOf = func(r metadata.Repo) time.Time { return sortTime(r.Created) }
		}
		sort.SliceStable(out, func(i, j int) bool {
			ti, tj := keyOf(out[i]), keyOf(out[j])
			// Zero times always sort last, regardless of direction.
			zi, zj := ti.IsZero(), tj.IsZero()
			if zi != zj {
				return zj
			}
			if ti.Equal(tj) {
				// Ties broken by name, following the chosen direction.
				if asc {
					return out[i].Name < out[j].Name
				}
				return out[i].Name > out[j].Name
			}
			if asc {
				return ti.Before(tj)
			}
			return ti.After(tj)
		})
	}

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

// sortTime is the time t sorts as: a time before 1970 as 1970, as
// BoltStore keys it.
func sortTime(t time.Time) time.Time {
	if !t.IsZero() && t.Before(time.Unix(0, 0)) {
		return time.Unix(0, 0)
	}
	return t
}

func (m *memStore) GetByPath(ctx context.Context, path string) (metadata.Repo, error) {
	if err := ctx.Err(); err != nil {
		return metadata.Repo{}, err
	}
	m.mu.RLock()
	defer m.mu.RUnlock()
	for _, r := range m.repos {
		if r.Path == path {
			return r, nil
		}
	}
	return metadata.Repo{}, metadata.ErrNotFound
}

func (m *memStore) Get(_ context.Context, name string) (metadata.Repo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	r, ok := m.repos[name]
	if !ok {
		return metadata.Repo{}, metadata.ErrNotFound
	}
	return r, nil
}

func (m *memStore) Create(_ context.Context, repo metadata.Repo) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.repos[repo.Name]; ok {
		return metadata.ErrExists
	}
	m.repos[repo.Name] = repo
	return nil
}

func (m *memStore) Modify(_ context.Context, name string, change func(metadata.Repo) (metadata.Repo, error)) (metadata.Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev, ok := m.repos[name]
	if !ok {
		return metadata.Repo{}, metadata.ErrNotFound
	}
	repo, err := change(prev)
	if err != nil {
		return metadata.Repo{}, err
	}
	if _, ok := m.repos[repo.Name]; ok && repo.Name != name {
		return metadata.Repo{}, metadata.ErrExists
	}
	delete(m.repos, name)
	m.repos[repo.Name] = repo
	return repo, nil
}

func (m *memStore) Delete(_ context.Context, name string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	if _, ok := m.repos[name]; !ok {
		return metadata.ErrNotFound
	}
	delete(m.repos, name)
	return nil
}
