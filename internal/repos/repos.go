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
}

// New returns a Manager over the catalog repos, storing repositories in the
// pool's filesystem: the one the catalog's paths are opened in.
func New(repos *metadata.Service, pool *git.Pool) *Manager {
	return &Manager{repos: repos, pool: pool, fs: pool.FS(), now: time.Now, newID: randomID}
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
	return repo, nil
}

// Update renames the repository named name, changes its description, makes
// it private or public, as c says, and returns its new catalog entry. Its storage stays where it is.
// The errors are those of metadata.Service.Update.
func (m *Manager) Update(ctx context.Context, name string, c Change) (metadata.Repo, error) {
	repo, err := m.repos.Get(ctx, name)
	if err != nil {
		return metadata.Repo{}, err
	}
	repo.Name, repo.Description, repo.Private = c.Name, c.Description, c.Private
	if err := m.repos.Update(ctx, name, repo); err != nil {
		return metadata.Repo{}, err
	}
	return repo, nil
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

// idAttempts is how many ids Create draws before giving up on finding a
// free path.
const idAttempts = 3

// randomID is a fresh random id: 128 bits, in lowercase base32.
func randomID() string {
	return strings.ToLower(rand.Text())
}
