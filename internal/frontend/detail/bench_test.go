// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// benchModel is newModel for a benchmark.
func benchModel(b *testing.B, build fixture) Model {
	b.Helper()
	t := &testing.T{}
	m := newModelIn(t, b.Context(), build, metadata.Repo{Name: "bench", Path: "repo", Description: "a repository to measure the screen with"})
	if t.Failed() {
		b.Fatal("fixture failed")
	}
	return m
}

// BenchmarkKeypress measures one cursor move on each list, split into the
// update (layout and cursor following included) and the frame it draws.
func BenchmarkKeypress(b *testing.B) {
	many := func(fs billy.Filesystem) error {
		bl := git_util.NewBareRepo(fs, "repo")
		for i := range 300 {
			bl.Write(fmt.Sprintf("f%03d.txt", i), "x\n")
		}
		return bl.Commit("many files").Err()
	}
	for _, c := range []struct {
		name  string
		build fixture
		tab   tab
	}{
		{"History", builder(git_util.LongHistory), tabHistory},
		{"Code", many, tabCode},
	} {
		m := switchTo(benchModel(b, c.build), c.tab)
		key := keyPress("j")
		b.Run(c.name+"/update", func(b *testing.B) {
			for b.Loop() {
				m, _ = m.Update(key)
			}
		})
		b.Run(c.name+"/view", func(b *testing.B) {
			for b.Loop() {
				_ = m.View()
			}
		})
	}
}

// BenchmarkReadContent measures classifying a large text file into display
// lines, which runs in the file view's load command.
func BenchmarkReadContent(b *testing.B) {
	const line = "\tif x := compute(a, b); x > limit {\t// tabs to expand\n"
	data := []byte(strings.Repeat(line, (900<<10)/len(line)))
	entry := git.TreeEntry{Path: "big.go", Kind: git.EntryFile}
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		readContent("key", "big.go", entry, data, nil)
	}
}

// BenchmarkHistoryPager pages through a history far longer than the cache,
// forward and then back, the way a user holding a paging key would.
func BenchmarkHistoryPager(b *testing.B) {
	fs := memfs.New()
	if err := git_util.LongHistory(fs, "repo").Err(); err != nil {
		b.Fatal(err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		b.Fatal(err)
	}
	head, err := r.Commit(context.Background(), "HEAD")
	if err != nil {
		b.Fatal(err)
	}
	const size = 5
	pages := git_util.LongHistoryCommits / size
	for b.Loop() {
		h := newHistoryPager(r, head.Hash)
		h.limit = 20 // a cache much shorter than the history
		for p := range pages {
			if _, _, err := h.page(context.Background(), p, size); err != nil {
				b.Fatal(err)
			}
		}
		for p := pages - 1; p >= 0; p-- {
			if _, _, err := h.page(context.Background(), p, size); err != nil {
				b.Fatal(err)
			}
		}
	}
}

// BenchmarkFindHits searches about 900 KiB of source, the size of the largest
// file shown, for a query that matches nowhere (the whole text is read) and
// one that matches on every line (stopping at findLimit).
func BenchmarkFindHits(b *testing.B) {
	const line = "    if x := compute(a, b); x > limit {    // tabs expanded\n"
	lines := textLines(strings.Repeat(line, (900<<10)/len(line)))
	for _, c := range []struct{ name, q string }{
		{"none/ascii-fold", "nowhere"},
		{"none/case", "Nowhere"},
		{"none/unicode-fold", "nöwhere"},
		{"every-line", "limit"},
	} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				findHits(lines, c.q)
			}
		})
	}
}
