// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package benchmark

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// oneRepo is a catalog of a single repository.
type oneRepo struct{ repo metadata.Repo }

func (s oneRepo) List(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
	return []metadata.Repo{s.repo}, nil
}

func (s oneRepo) Get(context.Context, string) (metadata.Repo, error)       { return s.repo, nil }
func (s oneRepo) GetByPath(context.Context, string) (metadata.Repo, error) { return s.repo, nil }
func (oneRepo) Create(context.Context, metadata.Repo) error                { return nil }
func (s oneRepo) Modify(context.Context, string, func(metadata.Repo) (metadata.Repo, error)) (metadata.Repo, error) {
	return s.repo, nil
}
func (oneRepo) Delete(context.Context, string, string) error { return nil }

// The terminal size every benchmark runs at.
const benchWidth, benchHeight = 120, 40

// openRepo builds a repository with build and runs the app to its detail
// screen, at benchWidth×benchHeight.
func openRepo(b *testing.B, build func(billy.Filesystem, string) *git_util.Builder) tea.Model {
	b.Helper()
	fs := memfs.New()
	if err := build(fs, "repo").Err(); err != nil {
		b.Fatal(err)
	}
	repo := metadata.Repo{Name: "bench", Path: "repo", Description: "a repository to measure the app with"}
	m := frontend.New(frontend.Options{
		Context: b.Context(),
		Repos:   metadata.NewService(oneRepo{repo}),
		Open:    func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Run(tea.Model(m), m.Init())
	tm = drive.Send(tm, tea.WindowSizeMsg{Width: benchWidth, Height: benchHeight})
	return drive.Press(tm, "enter", "enter") // past the hello screen, then open the repository
}

// frame is one message and the frame drawn after it.
func frame(m tea.Model, msg tea.Msg) tea.Model {
	m = drive.Send(m, msg)
	_ = m.View()
	return m
}

// manyFiles is a repository with a long directory listing.
func manyFiles(fs billy.Filesystem, rel string) *git_util.Builder {
	b := git_util.NewBareRepo(fs, rel)
	for i := range 300 {
		b.Write(fmt.Sprintf("f%03d.txt", i), "x\n")
	}
	return b.Commit("many files")
}

// BenchmarkKeypress moves the cursor (or scrolls) on each tab, and in an
// open source file, a frame per key.
func BenchmarkKeypress(b *testing.B) {
	for _, c := range []struct {
		name  string
		build func(billy.Filesystem, string) *git_util.Builder
		keys  []string // from the default tab
	}{
		{"README", git_util.LongReadme, nil},
		{"Code", manyFiles, nil}, // no README, so Code is the default
		{"History", git_util.LongHistory, []string{"tab", "tab"}},
		{"File", bigSource(64 << 10), []string{"enter"}}, // no README; open big.go
		{"FileBlame", bigSource(64 << 10), []string{"enter", "a"}},
	} {
		b.Run(c.name, func(b *testing.B) {
			m := drive.Press(openRepo(b, c.build), c.keys...)
			down, up := drive.Key("j"), drive.Key("k")
			i := 0
			for b.Loop() {
				key := down
				if i/40%2 == 1 { // down a screenful, then back up
					key = up
				}
				m = frame(m, key)
				i++
			}
		})
	}
}

// bigSource is a repository with one Go file of about size bytes.
func bigSource(size int) func(billy.Filesystem, string) *git_util.Builder {
	const chunk = "func f(x int) string {\n\tif x > 10 {\n\t\treturn \"big\" // comment\n\t}\n\treturn fmt.Sprintf(\"%d\", x)\n}\n"
	src := "package big\n\n" + strings.Repeat(chunk, size/len(chunk))
	return func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("big.go", src).Commit("a big file")
	}
}

// BenchmarkOpenFile opens a large source file from the Code tab and closes
// it again: loading the blob, splitting it into lines, highlighting and
// painting it, and drawing it.
func BenchmarkOpenFile(b *testing.B) {
	m := openRepo(b, bigSource(256<<10))
	enter, esc := drive.Key("enter"), drive.Key("esc")
	for b.Loop() {
		m = frame(m, enter)
		m = frame(m, esc)
	}
}

// BenchmarkFind finds in a source file of about 900 KiB with a match in
// nearly every chunk: finding again (enter), moving to the next match (n),
// and scrolling with the matches painted (j).
func BenchmarkFind(b *testing.B) {
	m := openRepo(b, bigSource(900<<10))
	m = drive.Press(m, "enter", ":", "b", "i", "g", "enter")
	b.Run("enter", func(b *testing.B) {
		for b.Loop() {
			m = frame(frame(m, drive.Key(":")), drive.Key("enter"))
		}
	})
	b.Run("next", func(b *testing.B) {
		for b.Loop() {
			m = frame(m, drive.Key("n"))
		}
	})
	b.Run("scroll", func(b *testing.B) {
		for b.Loop() {
			m = frame(m, drive.Key("j"))
		}
	})
}

// BenchmarkResize resizes the terminal on a long README, which re-wraps and
// re-renders it.
func BenchmarkResize(b *testing.B) {
	m := openRepo(b, git_util.LongReadme)
	sizes := []tea.WindowSizeMsg{{Width: 100, Height: benchHeight}, {Width: benchWidth, Height: benchHeight}}
	i := 0
	for b.Loop() {
		m = frame(m, sizes[i%2])
		i++
	}
}

// bigChange is bigSource's file, then a commit changing every tenth line of
// it.
func bigChange(size int) func(billy.Filesystem, string) *git_util.Builder {
	return func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := bigSource(size)(fs, rel)
		const chunk = "func f(x int) string {\n\tif x > 10 {\n\t\treturn \"big\" // comment\n\t}\n\treturn fmt.Sprintf(\"%d\", x)\n}\n"
		lines := strings.Split("package big\n\n"+strings.Repeat(chunk, size/len(chunk)), "\n")
		for i := 0; i < len(lines); i += 10 {
			lines[i] += " // changed"
		}
		return b.Write("big.go", strings.Join(lines, "\n")).Commit("change a big file")
	}
}

// BenchmarkDiff shows the diff of a commit changing every tenth line of a
// 256 KiB file: opening the file's diff from the list and going back (once
// diffed, it is cached), and scrolling it.
func BenchmarkDiff(b *testing.B) {
	m := openRepo(b, bigChange(256<<10))
	m = drive.Press(m, "d", "enter") // the Code tab's commit, then its file
	enter, esc := drive.Key("enter"), drive.Key("esc")
	b.Run("open", func(b *testing.B) {
		for b.Loop() {
			m = frame(m, esc)
			m = frame(m, enter)
		}
	})
	b.Run("scroll", func(b *testing.B) {
		for b.Loop() {
			m = frame(m, drive.Key("j"))
		}
	})
}
