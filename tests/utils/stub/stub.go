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
	"github.com/onee-only/sshtash/internal/storage/metadata"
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
		if err := f.build(fs, f.name); err != nil {
			return nil, nil, fmt.Errorf("stub: build %q: %w", f.name, err)
		}
		repo, err := metaFromRepo(fs, f.name, f.created)
		if err != nil {
			return nil, nil, fmt.Errorf("stub: catalog %q: %w", f.name, err)
		}
		repo.Description = f.description
		if err := store.Create(context.Background(), repo); err != nil {
			return nil, nil, fmt.Errorf("stub: put %q: %w", f.name, err)
		}
	}

	return fs, store, nil
}

// fixture is a catalogued repository: its name, which is also its path in the
// filesystem, and how to build it there.
type fixture struct {
	name        string
	description string
	created     time.Time
	build       func(fs billy.Filesystem, rel string) error
}

// fixtures is the fixed set of repositories the stub serves. Creation times are
// spaced an hour apart, in this order, so ordering by Created is observable.
var fixtures = func() []fixture {
	// builder adapts a Builder-returning fixture to fixture.build.
	builder := func(fn func(billy.Filesystem, string) *git_util.Builder) func(billy.Filesystem, string) error {
		return func(fs billy.Filesystem, rel string) error { return fn(fs, rel).Err() }
	}

	specs := []fixture{
		{
			name:        "linear-history",
			description: "Four commits on a single line, touching a README and a main.go.",
			build:       builder(git_util.LinearHistory),
		},
		{
			name:        "detailed-messages",
			description: "Commits with multi-paragraph messages, so selecting one in History shows its body.",
			build:       builder(git_util.DetailedMessages),
		},
		{
			name:        "multi-author",
			description: "One file edited back and forth by two different authors.",
			build:       builder(git_util.MultiAuthor),
		},
		{
			name:        "file-tree",
			description: "A single commit of nested directories and files to browse in the Code tab.",
			build:       builder(git_util.FileTree),
		},
		{
			name:        "branched",
			description: "A main line and a feature branch that diverges from it; HEAD is on the feature branch.",
			build:       builder(git_util.Branched),
		},
		{
			name:        "merged",
			description: "A feature branch merged back into the main line by a merge commit with two parents.",
			build:       builder(git_util.Merged),
		},
		{
			name:        "tagged",
			description: "Two releases marked by a lightweight tag and an annotated tag.",
			build:       builder(git_util.Tagged),
		},
		{
			name:        "renames-and-deletes",
			description: "A history that renames one file and deletes another, so some paths exist only in older commits.",
			build:       builder(git_util.RenamesAndDeletes),
		},
		{
			name:        "timed-history",
			description: "Commits months apart, made out of chronological order.",
			build:       builder(git_util.TimedHistory),
		},
		{
			name:        "long-history",
			description: "120 commits on a single line, one a day, so History runs over several pages.",
			build:       builder(git_util.LongHistory),
		},
		{
			name:        "long-readme",
			description: "A README hundreds of lines long, with tables, lists and code in several languages, so the README view has to scroll.",
			build:       builder(git_util.LongReadme),
		},
		{
			name:        "file-kinds",
			description: "One file of each kind a viewer must handle: text with tabs, CRLF and a very long line, Markdown, empty, binary, oversized, a symlink and a submodule.",
			build:       builder(git_util.FileKinds),
		},
		{
			name:        "empty",
			description: "A repository created but never pushed to: no commits, branches or tags.",
			build:       git_util.InitBareRepo,
		},
	}

	base := time.Date(2026, 1, 1, 9, 0, 0, 0, time.UTC)
	for i := range specs {
		specs[i].created = base.Add(time.Duration(i) * time.Hour)
	}
	return specs
}()

// metaFromRepo opens the repository at name and derives the catalog entry's
// activity time from HEAD. The Description is managed outside of git (set by the
// caller), so it is left empty here. A repository with no resolvable HEAD still
// yields a valid entry with a zero LastUpdate.
func metaFromRepo(fs billy.Filesystem, name string, created time.Time) (metadata.Repo, error) {
	r, err := git.Open(fs, name)
	if err != nil {
		return metadata.Repo{}, err
	}

	repo := metadata.Repo{
		Name:    name,
		Path:    name,
		Created: created,
	}
	if head := r.Head(); head != nil {
		repo.LastUpdate = head.Committer.When
	}
	return repo, nil
}
