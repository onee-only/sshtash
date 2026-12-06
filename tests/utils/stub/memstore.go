// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package stub

import (
	"context"
	"errors"
	"sort"
	"sync"
	"time"

	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// memStore is an in-memory metadata.Store used by the stub. It mirrors the
// ordering and pagination semantics of the real BoltStore (most-recent-first,
// zero times last, ties broken by name) so the stub behaves like production.
type memStore struct {
	mu    sync.RWMutex
	repos map[string]metadata.Repo
	// byPath is the name of the repository at each path: the one written
	// there last, as BoltStore's index has it.
	byPath map[string]string
}

var _ metadata.Store = (*memStore)(nil)

func newMemStore() *memStore {
	return &memStore{repos: make(map[string]metadata.Repo), byPath: make(map[string]string)}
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
	if name, ok := m.byPath[path]; ok {
		return m.repos[name], nil
	}
	return metadata.Repo{}, metadata.ErrNotFound
}

func (m *memStore) Get(_ context.Context, name string) (metadata.Repo, error) {
	m.mu.RLock()
	defer m.mu.RUnlock()
	return m.lookup(name)
}

// lookup is the repository named name, or else the one whose name it is
// in another case, if one alone is, as BoltStore finds it.
func (m *memStore) lookup(name string) (metadata.Repo, error) {
	if r, ok := m.repos[name]; ok {
		return r, nil
	}
	var found []metadata.Repo
	for k, r := range m.repos {
		if metadata.FoldName(k) == metadata.FoldName(name) {
			found = append(found, r)
		}
	}
	if len(found) != 1 {
		return metadata.Repo{}, metadata.ErrNotFound
	}
	return found[0], nil
}

// taken reports whether a repository but the one named but has name, in
// any case.
func (m *memStore) taken(name, but string) bool {
	for k := range m.repos {
		if k != but && metadata.FoldName(k) == metadata.FoldName(name) {
			return true
		}
	}
	return false
}

// errNoName refuses a repository with no name, as BoltStore does.
var errNoName = errors.New("stub: repository name is required")

func (m *memStore) Create(_ context.Context, repo metadata.Repo) error {
	if repo.Name == "" {
		return errNoName
	}
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.taken(repo.Name, "") {
		return metadata.ErrExists
	}
	m.put(repo)
	return nil
}

// put keeps repo, and indexes it by its path.
func (m *memStore) put(repo metadata.Repo) {
	m.repos[repo.Name] = repo
	if repo.Path != "" {
		m.byPath[repo.Path] = repo.Name
	}
}

// remove forgets r: its path too, unless another was written there since.
func (m *memStore) remove(r metadata.Repo) {
	delete(m.repos, r.Name)
	if m.byPath[r.Path] == r.Name {
		delete(m.byPath, r.Path)
	}
}

func (m *memStore) Modify(_ context.Context, name string, change func(metadata.Repo) (metadata.Repo, error)) (metadata.Repo, error) {
	m.mu.Lock()
	defer m.mu.Unlock()
	prev, err := m.lookup(name)
	if err != nil {
		return metadata.Repo{}, err
	}
	repo, err := change(prev)
	if err != nil {
		return metadata.Repo{}, err
	}
	if repo.Name == "" {
		return metadata.Repo{}, errNoName
	}
	if repo.Name != prev.Name && m.taken(repo.Name, prev.Name) {
		return metadata.Repo{}, metadata.ErrExists
	}
	m.remove(prev)
	m.put(repo)
	return repo, nil
}

func (m *memStore) Delete(_ context.Context, name, path string) error {
	m.mu.Lock()
	defer m.mu.Unlock()
	r, err := m.lookup(name)
	if err != nil {
		return err
	}
	if path != "" && r.Path != path {
		return metadata.ErrNotFound
	}
	m.remove(r)
	return nil
}
