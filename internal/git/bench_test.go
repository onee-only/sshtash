// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-git/v6/utils/diff"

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
	head, err := r.Commit(b.Context(), "HEAD")
	if err != nil {
		b.Fatal(err)
	}
	for b.Loop() {
		if _, err := r.Tree(b.Context(), head.Hash, "internal/db"); err != nil {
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

// annotated is a repository of 50 commits, each with an annotated tag,
// named vAa to vXb.
func annotated(b *testing.B) *Repository {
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
	return r
}

// BenchmarkTags lists tags, each peeled to its commit.
func BenchmarkTags(b *testing.B) {
	r := annotated(b)
	for b.Loop() {
		if _, err := r.Tags(b.Context()); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFindRev finds a tag of 50 by its name, as an address with a
// revision is.
func BenchmarkFindRev(b *testing.B) {
	r := annotated(b)
	for b.Loop() {
		if _, err := FindRev(b.Context(), r, "vXb"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkFileDiff diffs a 20000-line file with every 100th line changed,
// bypassing the cache.
func BenchmarkFileDiff(b *testing.B) {
	var before, after strings.Builder
	for i := range 20000 {
		line := fmt.Sprintf("line %d of a long file\n", i)
		before.WriteString(line)
		if i%100 == 0 {
			line = fmt.Sprintf("line %d changed\n", i)
		}
		after.WriteString(line)
	}
	for b.Loop() {
		if d := hunksOf(diff.Do(before.String(), after.String())); len(d.Hunks) != 200 {
			b.Fatalf("%d hunks, want 200", len(d.Hunks))
		}
	}
}
