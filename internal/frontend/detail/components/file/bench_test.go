// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package file_test

import (
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// BenchmarkLoad measures loading a large text file off the UI goroutine:
// reading it and preparing its lines (tabs expanded) and its language.
func BenchmarkLoad(b *testing.B) {
	const line = "\tif x := compute(a, b); x > limit {\t// tabs to expand\n"
	data := strings.Repeat(line, (900<<10)/len(line))
	r, commits := repo(b, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("big.go", data).Commit("big")
	})
	m := file.New(b.Context(), styles, sizes).SetSize(100, 30).Open("big.go")
	b.SetBytes(int64(len(data)))
	for b.Loop() {
		_, cmd := m.Unload().Load(r, commits[0].Hash)
		cmd()
	}
}
