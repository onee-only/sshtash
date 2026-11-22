// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package stub assembles a ready-to-serve pair of storage interfaces backed by
// in-memory git fixtures, for running the application without a real repository
// root or database.
//
// Build populates an in-memory billy filesystem with a handful of fixture
// repositories (via tests/utils/git) and a metadata.Store catalog whose entries
// point at them. The frontend lists repositories through the Store, and the git
// backend opens each repository's Path from the filesystem, so the two returned
// interfaces mirror exactly what the real transports (local/serve) wire up.
package stub

import (
	"context"
	"fmt"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// Build creates an in-memory filesystem populated with fixture repositories and
// a metadata.Store cataloguing them. The filesystem is where repositories are
// opened from (via internal/git using each Repo's Path); the Store is what the
// frontend lists.
//
// Each repository's metadata is derived from its own HEAD: LastUpdate is the
// HEAD committer time and Description is the HEAD subject, so the catalog looks
// like one an indexer would have produced from the repositories themselves.
func Build() (billy.Filesystem, metadata.Store, error) {
	fs := memfs.New()
	store := newMemStore()

	for _, f := range fixtures {
		if err := f.build(fs); err != nil {
			return nil, nil, fmt.Errorf("stub: build %q: %w", f.name, err)
		}
		repo, err := metaFromRepo(fs, f.name, f.path, f.created)
		if err != nil {
			return nil, nil, fmt.Errorf("stub: catalog %q: %w", f.name, err)
		}
		if err := store.Put(context.Background(), repo); err != nil {
			return nil, nil, fmt.Errorf("stub: put %q: %w", f.name, err)
		}
	}

	return fs, store, nil
}

// fixture ties a catalog name/path to a builder function that materialises the
// repository at that path inside the filesystem.
type fixture struct {
	name    string
	path    string
	created time.Time
	build   func(billy.Filesystem) error
}

// fixtures is the fixed set of repositories the stub serves. Creation times are
// spaced apart so ordering by Created is observable in the UI.
var fixtures = func() []fixture {
	base := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)

	// builderFn wraps a *git_util.Builder-returning fixture into Build's error
	// contract, binding the repository path.
	builderFn := func(fn func(billy.Filesystem, string) *git_util.Builder, rel string) func(billy.Filesystem) error {
		return func(fs billy.Filesystem) error { return fn(fs, rel).Err() }
	}

	specs := []struct {
		name string
		path string
		fn   func(billy.Filesystem, string) *git_util.Builder
	}{
		{"linear-history", "linear-history", git_util.LinearHistory},
		{"multi-author", "multi-author", git_util.MultiAuthor},
		{"file-tree", "file-tree", git_util.FileTree},
		{"branched", "branched", git_util.Branched},
		{"tagged", "tagged", git_util.Tagged},
		{"renames-and-deletes", "renames-and-deletes", git_util.RenamesAndDeletes},
		{"timed-history", "timed-history", git_util.TimedHistory},
	}

	out := make([]fixture, 0, len(specs)+1)
	for i, s := range specs {
		out = append(out, fixture{
			name:    s.name,
			path:    s.path,
			created: base.Add(time.Duration(i) * time.Hour),
			build:   builderFn(s.fn, s.path),
		})
	}

	// The merge fixture uses the git CLI and does not return a Builder. It is
	// best-effort: if git is unavailable the whole stub build fails, which is
	// acceptable for a developer-facing stub.
	out = append(out, fixture{
		name:    "merged",
		path:    "merged",
		created: base.Add(time.Duration(len(specs)) * time.Hour),
		build:   func(fs billy.Filesystem) error { return git_util.Merged(fs, "merged") },
	})
	return out
}()

// metaFromRepo opens the repository at path and derives its catalog entry from
// HEAD. A repository with no resolvable HEAD still yields a valid entry with
// zero times and an empty description.
func metaFromRepo(fs billy.Filesystem, name, path string, created time.Time) (metadata.Repo, error) {
	r, err := git.Open(fs, path)
	if err != nil {
		return metadata.Repo{}, err
	}

	repo := metadata.Repo{
		Name:    name,
		Path:    path,
		Created: created,
	}
	if head := r.Head(); head != nil {
		repo.Description = head.Subject
		repo.LastUpdate = head.When.When
	}
	return repo, nil
}
