// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package repos creates, updates and deletes repositories: a repository's
// catalog entry (internal/storage/metadata) together with its storage
// (internal/git), so the two stay in step.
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
	"slices"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/util"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/relpath"
	"github.com/onee-only/sshtash/internal/utils/tasks"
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
	// writes counts the changes being made, for Close: the Manager's
	// copies (see WithChanged) share it.
	writes *tasks.Group
}

// ErrClosed is a change asked of a Manager once it is closed.
var ErrClosed = errors.New("repos: closed: sshtash is stopping")

// start counts a change in, as it starts: refused once m is closed.
func (m *Manager) start() (end func(), err error) {
	end, ok := m.writes.Start()
	if !ok {
		return nil, ErrClosed
	}
	return end, nil
}

// Close has no change start any more, and waits for those being made to
// be done, or for ctx to be, whose error it returns then: so that the
// catalog may be closed. Its copies (see WithChanged) are closed with it.
// A nil Manager has none.
func (m *Manager) Close(ctx context.Context) error {
	if m == nil {
		return nil
	}
	select {
	case <-m.writes.Close():
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// Changes is what of a repository changed (see plugin.Hooks.Changed):
// ChangedRefs, ChangedCatalog, or both.
type Changes uint8

const (
	// ChangedRefs: its branches or tags, as a push or a fetch changes
	// them.
	ChangedRefs Changes = 1 << iota
	// ChangedCatalog: what the catalog has of it: it was made, renamed,
	// described, made private or public, or deleted.
	ChangedCatalog
	// ChangedAny: either, as may be: what changed while the plugin was not
	// running.
	ChangedAny = ChangedRefs | ChangedCatalog
)

// Has reports whether c has any of what.
func (c Changes) Has(what Changes) bool { return c&what != 0 }

// New returns a Manager over the catalog repos, storing repositories in the
// pool's filesystem: the one the catalog's paths are opened in.
func New(repos *metadata.Service, pool *git.Pool) *Manager {
	return &Manager{repos: repos, pool: pool, fs: pool.FS(), now: time.Now, newID: randomID, writes: &tasks.Group{}}
}

// WithChanged has changed told of each repository the Manager makes,
// updates, writes or deletes, by its Path, and what of it changed, once it
// has (the plugins: see host.Host.Changed). It must not wait.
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
	end, err := m.start()
	if err != nil {
		return metadata.Repo{}, err
	}
	defer end()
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
	end, err := m.start()
	if err != nil {
		return metadata.Repo{}, err
	}
	defer end()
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
// git.Pool.Lock). A repository deleted meanwhile is metadata.ErrNotFound,
// and not written; one renamed is written, as it is stored where it was.
// If write reports it changed the repository, even as it failed, its
// LastUpdate is now, and changed is told.
func (m *Manager) Write(ctx context.Context, repo metadata.Repo, write func(r *git.Repository) (changed bool, err error)) error {
	end, err := m.start()
	if err != nil {
		return err
	}
	defer end()
	unlock, err := m.pool.Lock(ctx, repo.Path)
	if err != nil {
		return err
	}
	defer unlock()
	if _, err := m.repos.GetByPath(ctx, repo.Path); err != nil {
		return fmt.Errorf("%w: %s", metadata.ErrNotFound, repo.Name)
	}
	r, err := m.pool.Open(repo.Path)
	if err != nil {
		return err
	}
	changed, err := write(r)
	if changed {
		// Recorded however the context ended: the repository did change.
		err = errors.Join(err, m.touch(context.WithoutCancel(ctx), repo.Path))
		m.tell(repo.Path, ChangedRefs)
	}
	return err
}

// touch has the repository stored at path last updated now, by whatever
// name it has: it may be renamed as it is, and is then found again.
func (m *Manager) touch(ctx context.Context, path string) error {
	var err error
	for range renameAttempts {
		var repo metadata.Repo
		if repo, err = m.repos.GetByPath(ctx, path); err != nil {
			return err
		}
		_, err = m.repos.Modify(ctx, repo.Name, func(r metadata.Repo) (metadata.Repo, error) {
			if r.Path != path {
				return metadata.Repo{}, errRenamed // and another took its name
			}
			r.LastUpdate = m.now()
			return r, nil
		})
		if !errors.Is(err, metadata.ErrNotFound) && !errors.Is(err, errRenamed) {
			return err
		}
	}
	return err
}

// errRenamed is what a change to a repository found by its name fails with
// when the name is another's since.
var errRenamed = errors.New("repos: renamed meanwhile")

// renameAttempts is how many times a change to a repository renamed as it
// is made looks for it again.
const renameAttempts = 3

// Delete removes the repository named name: from the catalog first, so it
// is gone at once, then its storage. A push to it under way is waited for
// (see git.Pool.Lock). A missing repository is metadata.ErrNotFound; storage
// that could not be removed is ErrStorageLeft.
func (m *Manager) Delete(ctx context.Context, name string) error {
	end, err := m.start()
	if err != nil {
		return err
	}
	defer end()
	var repo metadata.Repo
	var unlock func()
	for i := 0; ; i++ {
		r, err := m.repos.Get(ctx, name)
		if err != nil {
			return err
		}
		if unlock, err = m.pool.Lock(ctx, r.Path); err != nil {
			return err
		}
		// Named so still, or the name is another's since, renamed to it
		// as this one waited: that one's lock is taken instead.
		if now, err := m.repos.Get(ctx, name); err != nil || now.Path == r.Path {
			if err != nil {
				unlock()
				return err
			}
			repo = r
			break
		}
		unlock()
		if i == renameAttempts {
			return fmt.Errorf("%w: %s", errRenamed, name)
		}
	}
	defer unlock()
	// Only if it is the one locked still: renamed since, the name may be
	// another's, which is not to be taken out of the catalog.
	if err := m.repos.DeleteAt(ctx, name, repo.Path); err != nil {
		return err
	}
	m.pool.Forget(repo.Path)
	// Gone from the catalog, whatever becomes of its storage.
	defer m.tell(repo.Path, ChangedCatalog)
	// Within the filesystem, as path.Clean would keep it; never its root,
	// which would remove every repository.
	rel := relpath.Clean(repo.Path)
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
		top, _, _ := strings.Cut(relpath.Clean(r.Path), "/")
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
