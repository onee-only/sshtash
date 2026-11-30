// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package repos creates, updates and deletes repositories: a repository's
// catalog entry (internal/metadata) together with its storage (internal/git),
// so the two stay in step.
//
// A repository is stored under a path of its own that has nothing to do with
// its name (Repo.Path is a random id), so renaming one only changes the
// catalog, and a name that was deleted can be taken again at once.
package repos

import (
	"context"
	"crypto/rand"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/util"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
)

// ErrStorageLeft is returned, wrapped, by Delete when the repository left
// the catalog but its storage could not be removed: the repository is gone
// as far as sshtash is concerned, and its directory is left over.
var ErrStorageLeft = errors.New("repos: the repository's storage was left behind")

// Manager makes the changes. It is safe for concurrent use.
type Manager struct {
	repos *metadata.Service
	pool  *git.Pool
	fs    billy.Filesystem // holds the repositories, as Repo.Path is relative to
	now   func() time.Time
	newID func() string
	// changed is told of each repository changed, by its Path, and what of
	// it; nil for nobody.
	changed func(id string, what Changes)
}

// Changes is what of a repository changed.
type Changes uint8

const (
	// ChangedRefs: its branches or tags, as a push or a fetch changes them.
	ChangedRefs Changes = 1 << iota
	// ChangedCatalog: what the catalog has of it: it was made, renamed,
	// described, made private or public, or deleted.
	ChangedCatalog
	// ChangedAny: either, as may be: what changed while no one was told.
	ChangedAny = ChangedRefs | ChangedCatalog
)

// Has reports whether c has any of what.
func (c Changes) Has(what Changes) bool { return c&what != 0 }

// New returns a Manager over the catalog repos, storing repositories in the
// pool's filesystem: the one the catalog's paths are opened in.
func New(repos *metadata.Service, pool *git.Pool) *Manager {
	return &Manager{repos: repos, pool: pool, fs: pool.FS(), now: time.Now, newID: randomID}
}

// WithChanged has changed told of each repository the Manager makes,
// updates, writes or deletes, by its Path, and what of it changed, once it
// has (the plugins: see pluginhost.Host.Changed). It must not wait.
func (m *Manager) WithChanged(changed func(id string, what Changes)) *Manager {
	c := *m
	c.changed = changed
	return &c
}

// tell tells changed of what of the repository at id changed.
func (m *Manager) tell(id string, what Changes) {
	if m.changed != nil {
		m.changed(id, what)
	}
}

// Change is what a repository is to be: what Create makes it, and what
// Update changes it to.
type Change struct {
	Name        string
	Description string
	Private     bool
}

// Create makes an empty repository as c says, and returns its catalog
// entry. An invalid name or description is an error wrapping
// metadata.ErrInvalid, and a taken name metadata.ErrExists; either way
// nothing is created.
func (m *Manager) Create(ctx context.Context, c Change) (metadata.Repo, error) {
	now, name := m.now(), c.Name
	repo := metadata.Repo{Name: name, Description: c.Description, Private: c.Private, Created: now, LastUpdate: now}
	// A name already taken is refused before making the storage; the
	// catalog refuses anything else (and a name taken since) after.
	if _, err := m.repos.Get(ctx, name); err == nil {
		return metadata.Repo{}, metadata.ErrExists
	} else if !errors.Is(err, metadata.ErrNotFound) {
		return metadata.Repo{}, err
	}

	// A fresh id is all but certain to be free (128 random bits), but Init
	// never takes over a path that is taken: another id is drawn then.
	var err error
	for range idAttempts {
		repo.Path = m.newID() + ".git"
		if err = git.Init(m.fs, repo.Path); !errors.Is(err, git.ErrExists) {
			break
		}
	}
	if err != nil {
		return metadata.Repo{}, fmt.Errorf("repos: create %s: %w", name, err)
	}
	// The name may have been taken since: the catalog decides.
	if err := m.repos.Create(ctx, repo); err != nil {
		_ = util.RemoveAll(m.fs, repo.Path)
		return metadata.Repo{}, err
	}
	m.tell(repo.Path, ChangedCatalog)
	return repo, nil
}

// Update renames the repository named name, changes its description, makes
// it private or public, as c says, and returns its new catalog entry. Its storage stays where it is.
// The errors are those of metadata.Service.Modify. What c does not say, the
// repository's last update for one, is kept as it is then, whatever changed
// it since it was last read.
func (m *Manager) Update(ctx context.Context, name string, c Change) (metadata.Repo, error) {
	repo, err := m.repos.Modify(ctx, name, func(r metadata.Repo) (metadata.Repo, error) {
		r.Name, r.Description, r.Private = c.Name, c.Description, c.Private
		return r, nil
	})
	if err == nil {
		m.tell(repo.Path, ChangedCatalog)
	}
	return repo, err
}

// Write has write change the repository repo, as catalogued, with it to
// itself: no push to it, other Write or deletion meanwhile (see
// git.Pool.Lock). A repository deleted or renamed meanwhile is
// metadata.ErrNotFound, and not written. If write reports it changed the
// repository, even as it failed, its LastUpdate is now, and changed is
// told.
func (m *Manager) Write(ctx context.Context, repo metadata.Repo, write func(r *git.Repository) (changed bool, err error)) error {
	unlock, err := m.pool.Lock(ctx, repo.Path)
	if err != nil {
		return err
	}
	defer unlock()
	if now, err := m.repos.Get(ctx, repo.Name); err != nil || now.Path != repo.Path {
		return fmt.Errorf("%w: %s", metadata.ErrNotFound, repo.Name)
	}
	r, err := m.pool.Open(repo.Path)
	if err != nil {
		return err
	}
	changed, err := write(r)
	if changed {
		// Recorded however the context ended: the repository did change.
		_, touchErr := m.repos.Modify(context.WithoutCancel(ctx), repo.Name, func(r metadata.Repo) (metadata.Repo, error) {
			r.LastUpdate = m.now()
			return r, nil
		})
		err = errors.Join(err, touchErr)
		m.tell(repo.Path, ChangedRefs)
	}
	return err
}

// Delete removes the repository named name: from the catalog first, so it
// is gone at once, then its storage. A push to it under way is waited for
// (see git.Pool.Lock). A missing repository is metadata.ErrNotFound; storage
// that could not be removed is ErrStorageLeft.
func (m *Manager) Delete(ctx context.Context, name string) error {
	repo, err := m.repos.Get(ctx, name)
	if err != nil {
		return err
	}
	unlock, err := m.pool.Lock(ctx, repo.Path)
	if err != nil {
		return err
	}
	defer unlock()
	if err := m.repos.Delete(ctx, name); err != nil {
		return err
	}
	m.pool.Forget(repo.Path)
	// Gone from the catalog, whatever becomes of its storage.
	defer m.tell(repo.Path, ChangedCatalog)
	// Within the filesystem, as path.Clean would keep it; never its root,
	// which would remove every repository.
	rel := strings.TrimPrefix(path.Clean("/"+repo.Path), "/")
	if rel == "" {
		return fmt.Errorf("%w: %s is stored at the root", ErrStorageLeft, name)
	}
	if err := util.RemoveAll(m.fs, rel); err != nil {
		return fmt.Errorf("%w: %s at %s: %w", ErrStorageLeft, name, repo.Path, err)
	}
	return nil
}

// Orphans are the paths at the top of the storage that no repository in
// the catalog is stored at, sorted: what a crash between making a
// repository's storage and cataloguing it, or between taking it out of the
// catalog and removing its storage, leaves behind. Nothing is removed.
func (m *Manager) Orphans(ctx context.Context) ([]string, error) {
	listed, err := m.repos.List(ctx, metadata.ListOptions{OrderBy: metadata.OrderByName})
	if err != nil {
		return nil, err
	}
	used := make(map[string]bool, len(listed))
	for _, r := range listed {
		// The first segment: a repository stored deeper keeps what it is in.
		top, _, _ := strings.Cut(strings.TrimPrefix(path.Clean("/"+r.Path), "/"), "/")
		used[top] = true
	}
	entries, err := m.fs.ReadDir("")
	if err != nil {
		return nil, err
	}
	var orphans []string
	for _, e := range entries {
		if !used[e.Name()] {
			orphans = append(orphans, e.Name())
		}
	}
	slices.Sort(orphans)
	return orphans, nil
}

// idAttempts is how many ids Create draws before giving up on finding a
// free path.
const idAttempts = 3

// randomID is a fresh random id: 128 bits, in lowercase base32.
func randomID() string {
	return strings.ToLower(rand.Text())
}
