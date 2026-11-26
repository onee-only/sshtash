// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// BenchmarkTree lists a directory at a commit hash, as the Code tab does on
// every directory it enters.
func BenchmarkTree(b *testing.B) {
	fs := memfs.New()
	if err := git_util.FileTree(fs, "repo").Err(); err != nil {
		b.Fatal(err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		b.Fatal(err)
	}
	head, err := r.Commit("HEAD")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := r.Tree(head.Hash, "internal/db"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBlame blames a file whose every line comes from a different commit,
// over a 120-commit history, bypassing the cache.
func BenchmarkBlame(b *testing.B) {
	r := openBuilt(b, git_util.LongHistory)
	head, err := r.commitObject("HEAD")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := blame(head, "CHANGELOG.md"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkBlameUnchanged blames a file written by the first of 120 commits,
// which the blame has to walk all the way back to.
func BenchmarkBlameUnchanged(b *testing.B) {
	r := openBuilt(b, git_util.LongHistory)
	head, err := r.commitObject("HEAD")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := blame(head, "README.md"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkTags lists tags, each peeled to its commit.
func BenchmarkTags(b *testing.B) {
	fs := memfs.New()
	builder := git_util.NewBareRepo(fs, "repo").Write("f", "x\n").Commit("one")
	for i := range 50 {
		builder.Write("f", string(rune('a'+i%26))+"\n").Commit("next").AnnotatedTag("v"+string(rune('A'+i%26))+string(rune('a'+i/26)), "release\n")
	}
	if err := builder.Err(); err != nil {
		b.Fatal(err)
	}
	r, err := Open(fs, "repo")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := r.Tags(); err != nil {
			b.Fatal(err)
		}
	}
}
