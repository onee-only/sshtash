// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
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
		key := drive.Key("j")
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

// BenchmarkReadContent measures preparing a large text file for display (its
// lines and language), which runs in the file view's load command.
func BenchmarkReadContent(b *testing.B) {
	const line = "\tif x := compute(a, b); x > limit {\t// tabs to expand\n"
	data := []byte(strings.Repeat(line, (900<<10)/len(line)))
	f := browse.File{Kind: browse.Text, Size: len(data), Data: data}
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		readContent("key", "big.go", f, nil)
	}
}

// BenchmarkFindHits searches about 900 KiB of source, the size of the largest
// file shown, for a query that matches nowhere (the whole text is read) and
// one that matches on every line (stopping at findLimit).
func BenchmarkFindHits(b *testing.B) {
	const line = "    if x := compute(a, b); x > limit {    // tabs expanded\n"
	lines := text.Lines(strings.Repeat(line, (900<<10)/len(line)))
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
