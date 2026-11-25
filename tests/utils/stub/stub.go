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
// Each repository's LastUpdate is derived from its own HEAD committer time, so
// the catalog looks like one an indexer would have produced from the
// repositories themselves. Description and Created are fixed per fixture.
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
		repo.Description = f.description
		if err := store.Put(context.Background(), repo); err != nil {
			return nil, nil, fmt.Errorf("stub: put %q: %w", f.name, err)
		}
	}

	return fs, store, nil
}

// fixture ties a catalog name/path to a builder function that materialises the
// repository at that path inside the filesystem.
type fixture struct {
	name        string
	path        string
	description string
	created     time.Time
	build       func(billy.Filesystem) error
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
		name        string
		path        string
		description string
		fn          func(billy.Filesystem, string) *git_util.Builder
	}{
		{
			"linear-history", "linear-history",
			"A tiny project whose history is a single, unbranched line of commits — the simplest possible shape to read a log against.",
			git_util.LinearHistory,
		},
		{
			"detailed-messages", "detailed-messages",
			"Commits that carry full, multi-paragraph messages, so selecting one in the history reveals its complete body beneath the subject.",
			git_util.DetailedMessages,
		},
		{
			"multi-author", "multi-author",
			"The same file, edited back and forth by several different authors, so author columns and attribution have something to show.",
			git_util.MultiAuthor,
		},
		{
			"file-tree", "file-tree",
			"Nothing but a scaffolded directory layout: nested folders and files to exercise tree views and path navigation.",
			git_util.FileTree,
		},
		{
			"branched", "branched",
			"A main line plus a feature branch that diverges from it, useful for testing branch listings and side-by-side history.",
			git_util.Branched,
		},
		{
			"tagged", "tagged",
			"A short release history annotated with version tags, so tag resolution and the release timeline have real refs to follow.",
			git_util.Tagged,
		},
		{
			"renames-and-deletes", "renames-and-deletes",
			"A history that renames and removes files as it goes, to stress rename detection and the handling of paths that no longer exist.",
			git_util.RenamesAndDeletes,
		},
		{
			"timed-history", "timed-history",
			"Commits deliberately spread across many months so date grouping, relative times, and chronological sorting are visible.",
			git_util.TimedHistory,
		},
		{
			"long-history", "long-history",
			"A hundred and twenty commits on a single line, one a day, so the history runs over several pages and paging through it can be tried.",
			git_util.LongHistory,
		},
		{
			"long-readme", "long-readme",
			"A README hundreds of lines long, with tables, lists and code in several languages, so the README view has to scroll.",
			git_util.LongReadme,
		},
		{
			"file-kinds", "file-kinds",
			"One file of each kind a viewer must handle: text with tabs, CRLF and a very long line, Markdown, empty, binary, oversized, a symlink and a submodule.",
			git_util.FileKinds,
		},
	}

	out := make([]fixture, 0, len(specs)+2)
	for i, s := range specs {
		out = append(out, fixture{
			name:        s.name,
			path:        s.path,
			description: s.description,
			created:     base.Add(time.Duration(i) * time.Hour),
			build:       builderFn(s.fn, s.path),
		})
	}

	// The merge fixture uses the git CLI and does not return a Builder. It is
	// best-effort: if git is unavailable the whole stub build fails, which is
	// acceptable for a developer-facing stub.
	out = append(out, fixture{
		name:        "merged",
		path:        "merged",
		description: "Two lines of work brought together by a real merge commit, so merge parents and the shape of a converged history are present.",
		created:     base.Add(time.Duration(len(specs)) * time.Hour),
		build:       func(fs billy.Filesystem) error { return git_util.Merged(fs, "merged") },
	})

	// A freshly created repository nothing has been pushed to: no commits,
	// no branches, no tags.
	out = append(out, fixture{
		name:        "empty",
		path:        "empty",
		description: "A repository that was created but never pushed to, so screens have to cope with no commits, branches or tags at all.",
		created:     base.Add(time.Duration(len(specs)+1) * time.Hour),
		build:       func(fs billy.Filesystem) error { return git_util.InitBareRepo(fs, "empty") },
	})
	return out
}()

// metaFromRepo opens the repository at path and derives the catalog entry's
// activity time from HEAD. The Description is managed outside of git (set by the
// caller), so it is left empty here. A repository with no resolvable HEAD still
// yields a valid entry with a zero LastUpdate.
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
		repo.LastUpdate = head.Committer.When
	}
	return repo, nil
}
