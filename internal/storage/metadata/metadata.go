// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package metadata owns the catalog of repositories: which repositories exist
// and the information about them that is managed outside of git itself (their
// unique name, a filesystem path to open them at, a human description, and so
// on).
//
// The source of truth is a database, abstracted behind the Store interface so
// the concrete engine can be chosen later. metadata deliberately knows nothing
// about git internals: it hands out a Repo's Path, and callers open that path
// through internal/git to read the repository's contents.
package metadata

import (
	"context"
	"errors"
	"slices"
	"strings"
	"time"
)

// ErrNotFound is returned by Store and Service when no repository with the
// requested name exists.
var ErrNotFound = errors.New("metadata: repository not found")

// ErrExists is returned by Store and Service when a repository is created, or
// renamed, under a name another repository has.
var ErrExists = errors.New("metadata: repository already exists")

// OrderBy selects the field a listing is ordered by. The direction (ascending
// or descending) is chosen separately via Direction. Repositories with a zero
// time always sort last when ordering by a time field, regardless of
// direction.
type OrderBy int

const (
	// OrderByUpdate orders by LastUpdate. It is the zero value, so an unset
	// ListOptions.OrderBy means this.
	OrderByUpdate OrderBy = iota
	// OrderByCreated orders by Created.
	OrderByCreated
	// OrderByName orders lexicographically by Name.
	OrderByName
)

// Direction selects whether an ordering runs descending or ascending.
type Direction int

const (
	// DirDesc orders descending: most-recent-first for time fields, Z→A for
	// name. It is the zero value, so an unset ListOptions.Direction means
	// this.
	DirDesc Direction = iota
	// DirAsc orders ascending: oldest-first for time fields, A→Z for name.
	DirAsc
)

// ListOptions controls how List enumerates the catalog.
type ListOptions struct {
	// OrderBy selects the field to order by. Defaults to OrderByUpdate.
	OrderBy OrderBy
	// Direction selects ascending or descending order. Defaults to DirDesc.
	Direction Direction
	// Query, when non-empty, keeps only the repositories that match it (see
	// Repo.Matches).
	Query string
	// PublicOnly keeps only the repositories that are not Private.
	PublicOnly bool
	// Offset skips this many repositories from the start of the ordering.
	Offset int
	// Limit caps the number of repositories returned. A non-positive Limit
	// means no limit.
	Limit int
}

// RepoID identifies a repository for as long as it exists: its Repo.Path,
// which a rename does not change. It is what a plugin keys what it keeps of
// a repository by.
type RepoID = string

// Repo is a repository as catalogued. Its Path is its RepoID.
type Repo struct {
	// Name is the repository's unique, human-facing identifier (e.g.
	// "my-project"). It is the key the catalog finds it by, in any case
	// (see FoldName).
	Name string
	// Path is the location at which the repository can be opened, relative to
	// the filesystem that holds repositories.
	Path string
	// Description is a short human description managed outside of git.
	Description string
	// Created is when the repository was added to the catalog, if tracked.
	// Zero when unknown.
	Created time.Time
	// LastUpdate is the repository's most recent activity, if tracked. Zero
	// when unknown.
	LastUpdate time.Time
	// Private repositories are the admin's alone: to anyone else, they do
	// not exist.
	Private bool `json:",omitempty"`
}

// matches reports whether r passes a listing's filter query: an empty query
// matches everything, otherwise the query must be a case-insensitive
// substring of the Name or the Description.
func matches(r Repo, query string) bool {
	if query == "" {
		return true
	}
	q := strings.ToLower(query)
	return strings.Contains(strings.ToLower(r.Name), q) ||
		strings.Contains(strings.ToLower(r.Description), q)
}

// Keeps reports whether a listing with these options keeps r, before it is
// paginated: whether r matches the Query, and is public if only public
// repositories are listed.
func (o ListOptions) Keeps(r Repo) bool {
	return (!o.PublicOnly || !r.Private) && matches(r, o.Query)
}

// Store is the persistence boundary for repository metadata, implemented by
// BoltStore. Implementations must be safe for concurrent use.
type Store interface {
	// List returns repositories from the catalog ordered and paginated
	// according to opts.
	List(ctx context.Context, opts ListOptions) ([]Repo, error)
	// Get returns the repository with the given name, or, if there is
	// none, the one whose name it is in another case, if one alone is;
	// else ErrNotFound.
	Get(ctx context.Context, name string) (Repo, error)
	// GetByPath returns the repository stored at path (its Path), or
	// ErrNotFound.
	GetByPath(ctx context.Context, path string) (Repo, error)
	// Create adds repo to the catalog, or returns ErrExists if its Name is
	// taken, in any case: names differing in case alone are one.
	Create(ctx context.Context, repo Repo) error
	// Modify changes the repository named name (as Get finds it) to what
	// change makes of it, which may rename it, and returns what it became. Nothing else
	// changes the repository between change being given it and what change
	// returns being written. It returns ErrNotFound if there is no such
	// repository, ErrExists if it is renamed to a name another repository
	// has, in any case, and change's error if it fails, changing nothing.
	Modify(ctx context.Context, name string, change func(Repo) (Repo, error)) (Repo, error)
	// Delete removes the repository with the given name (as Get finds it),
	// if path is "" or its Path. Deleting a name that does not exist, or is
	// that of a repository at another path, returns ErrNotFound.
	Delete(ctx context.Context, name, path string) error
}

// Service is the application-facing view over the metadata Store. The frontend
// depends on this type rather than on a concrete database, so the storage
// engine can change without touching the UI.
type Service struct {
	store Store
}

// NewService returns a Service backed by the given Store.
func NewService(store Store) *Service {
	return &Service{store: store}
}

// List returns the catalog's repositories ordered and paginated per opts.
func (s *Service) List(ctx context.Context, opts ListOptions) ([]Repo, error) {
	return s.store.List(ctx, opts)
}

// Get returns a single repository's metadata by name, in any case (see
// Store.Get), or ErrNotFound.
func (s *Service) Get(ctx context.Context, name string) (Repo, error) {
	return s.store.Get(ctx, name)
}

// Visible returns the repository named name as a viewer sees it, the admin
// or not: to anyone but the admin, a private repository does not exist
// (ErrNotFound).
func (s *Service) Visible(ctx context.Context, name string, admin bool) (Repo, error) {
	repo, err := s.store.Get(ctx, name)
	if err == nil && repo.Private && !admin {
		return Repo{}, ErrNotFound
	}
	return repo, err
}

// GetByPath returns the repository stored at path, or ErrNotFound: Path
// stays as a repository is renamed.
func (s *Service) GetByPath(ctx context.Context, path string) (Repo, error) {
	return s.store.GetByPath(ctx, path)
}

// Create adds repo to the catalog. Its name and description must be valid
// (ValidateName, ValidateDescription; else an error wrapping ErrInvalid), and
// its name free, in any case (else ErrExists).
func (s *Service) Create(ctx context.Context, repo Repo) error {
	if err := validate(repo); err != nil {
		return err
	}
	return s.store.Create(ctx, repo)
}

// Modify changes the repository named name to what change makes of it, at
// once (see Store.Modify), and returns what it became: change is given the
// repository as it is, so what it leaves alone stays as it is, whoever
// changed it last. The new name and description must be valid (else an
// error wrapping ErrInvalid), and a new name free, in any case (else
// ErrExists); a missing repository is ErrNotFound. A name an older sshtash
// took, which ValidateName would not now, may be kept: it is only checked
// if it changes.
func (s *Service) Modify(ctx context.Context, name string, change func(Repo) (Repo, error)) (Repo, error) {
	return s.store.Modify(ctx, name, func(prev Repo) (Repo, error) {
		r, err := change(prev)
		if err != nil {
			return Repo{}, err
		}
		if r.Name != prev.Name {
			if err := ValidateName(r.Name); err != nil {
				return Repo{}, err
			}
		}
		return r, ValidateDescription(r.Description)
	})
}

// Misnamed is the repositories named as the catalog would not now take, by
// an older sshtash: those whose names ValidateName refuses (invalid), and
// those whose names differ in case alone (clashing), which are found by
// their names only as written. Every list is sorted.
func (s *Service) Misnamed(ctx context.Context) (invalid []string, clashing [][]string, err error) {
	repos, err := s.store.List(ctx, ListOptions{})
	if err != nil {
		return nil, nil, err
	}
	slices.SortFunc(repos, func(a, b Repo) int { return strings.Compare(a.Name, b.Name) })
	folded := map[string][]string{}
	var keys []string
	for _, r := range repos {
		if ValidateName(r.Name) != nil {
			invalid = append(invalid, r.Name)
		}
		k := FoldName(r.Name)
		if folded[k] == nil {
			keys = append(keys, k)
		}
		folded[k] = append(folded[k], r.Name)
	}
	for _, k := range keys {
		if len(folded[k]) > 1 {
			clashing = append(clashing, folded[k])
		}
	}
	return invalid, clashing, nil
}

// Delete removes the repository named name from the catalog, or returns
// ErrNotFound.
func (s *Service) Delete(ctx context.Context, name string) error {
	return s.store.Delete(ctx, name, "")
}

// DeleteAt removes the repository named name from the catalog if it is
// the one stored at path, or returns ErrNotFound: as one checks and
// deletes, it cannot become another's by a rename between.
func (s *Service) DeleteAt(ctx context.Context, name, path string) error {
	return s.store.Delete(ctx, name, path)
}

// validate reports whether repo's name and description are valid.
func validate(repo Repo) error {
	if err := ValidateName(repo.Name); err != nil {
		return err
	}
	return ValidateDescription(repo.Description)
}
