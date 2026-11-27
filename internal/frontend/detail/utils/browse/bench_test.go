// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package browse

import (
	"testing"

	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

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
	head, err := r.Commit(b.Context(), "HEAD")
	if err != nil {
		b.Fatal(err)
	}
	const size = 5
	pages := git_util.LongHistoryCommits / size
	for b.Loop() {
		h := NewPager(r, head.Hash)
		h.limit = 20 // a cache much shorter than the history
		for p := range pages {
			if _, _, err := h.Page(b.Context(), p, size); err != nil {
				b.Fatal(err)
			}
		}
		for p := pages - 1; p >= 0; p-- {
			if _, _, err := h.Page(b.Context(), p, size); err != nil {
				b.Fatal(err)
			}
		}
	}
}
