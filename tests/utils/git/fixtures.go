// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git_util

import (
	_ "embed"
	"fmt"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6"
)

// LinearHistory builds a repo with a straight line of commits touching a
// handful of files, suitable for exercising log/commit-list rendering.
func LinearHistory(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("README.md", "# project\n\ninitial readme\n").
		Commit("initial commit").
		Write("main.go", "package main\n\nfunc main() {}\n").
		Commit("add main").
		Write("README.md", "# project\n\nnow with docs\n").
		Commit("expand readme").
		Write("main.go", "package main\n\nfunc main() {\n\tprintln(\"hi\")\n}\n").
		Commit("print greeting")
}

// DetailedMessages builds a repo whose commits carry full, multi-paragraph
// messages (a subject line followed by an explanatory body), so the history
// view's expansion of the selected commit's body has something to render. A
// plain single-line commit is mixed in so the collapsed case is visible too.
func DetailedMessages(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("README.md", "# detailed\n\ncommits here have real messages\n").
		Commit("initial commit").
		Write("server.go", "package main\n\nfunc main() {}\n").
		Commit("add the server entry point\n\n"+
			"This is where the process starts. For now it does nothing, but it\n"+
			"gives later commits a main package to build on.").
		Write("server.go", "package main\n\nimport \"log\"\n\nfunc main() { log.Println(\"up\") }\n").
		Commit("log a startup line").
		Write("config.go", "package main\n\ntype Config struct{}\n").
		Commit("introduce a config struct\n\n" +
			"Configuration will grow into flags and a file, so it gets its own\n" +
			"type from the start.\n\n" +
			"No fields are wired up yet; this only reserves the shape.")
}

// MultiAuthor builds a repo where distinct authors edit overlapping lines of
// the same file, so its lines have different last authors.
func MultiAuthor(fs billy.Filesystem, rel string) *Builder {
	alice := Author{Name: "Alice", Email: "alice@example.com"}
	bob := Author{Name: "Bob", Email: "bob@example.com"}

	return NewBareRepo(fs, rel).
		Write("poem.txt", "line one\nline two\nline three\n").
		CommitBy("alice writes the poem", alice).
		Write("poem.txt", "line one\nline two edited by bob\nline three\n").
		CommitBy("bob edits line two", bob).
		Write("poem.txt", "line one\nline two edited by bob\nline three\nline four\n").
		CommitBy("alice appends line four", alice)
}

// FileTree builds a repo with a nested directory layout so a file browser has
// directories, files, and multiple levels to render at HEAD.
func FileTree(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("README.md", "# tree fixture\n").
		Write("go.mod", "module example.com/tree\n\ngo 1.27\n").
		Write("cmd/app/main.go", "package main\n\nfunc main() {}\n").
		Write("internal/db/db.go", "package db\n").
		Write("internal/db/db_test.go", "package db\n").
		Write("docs/guide.md", "# guide\n").
		Write("docs/img/logo.txt", "LOGO\n").
		Commit("scaffold project tree")
}

// Branched builds a repo with a main line and a feature branch that has
// diverged, for branch listing and per-branch history. HEAD is left on the
// feature branch; the default branch still exists.
func Branched(fs billy.Filesystem, rel string) *Builder {
	b := NewBareRepo(fs, rel).
		Write("app.txt", "v1\n").
		Commit("base commit")

	base := b.DefaultBranch()

	b.Branch("feature/widget").
		Write("widget.txt", "widget\n").
		Commit("add widget on feature")

	// Advance the default branch too, so the two lines diverge.
	b.Checkout(base).
		Write("app.txt", "v1\nmain advances\n").
		Commit("advance main")

	return b.Checkout("feature/widget")
}

// Merged builds a repo where a feature branch is merged back into the default
// branch by a real (non fast-forward) merge commit with two parents. HEAD is
// left on the default branch, at the merge.
func Merged(fs billy.Filesystem, rel string) *Builder {
	b := NewBareRepo(fs, rel).
		Write("base.txt", "base\n").
		Commit("base")
	base := b.DefaultBranch()

	b.Branch("feature/login").
		Write("login.go", "package login\n").
		Commit("implement login")

	// Move the default branch on so the two lines diverge, then merge the
	// feature in: the merged tree is the default branch's plus login.go.
	return b.Checkout(base).
		Write("base.txt", "base\nmain moved on\n").
		Commit("move main").
		Write("login.go", "package login\n").
		CommitMerge("feature/login", "merge feature/login")
}

// Tagged builds a repo with a release history marked by both a lightweight tag
// and an annotated tag, for tag/release listing.
func Tagged(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("version.txt", "0.1.0\n").
		Commit("release 0.1.0").
		Tag("v0.1.0").
		Write("version.txt", "0.2.0\n").
		Commit("release 0.2.0").
		AnnotatedTag("v0.2.0", "Second release\n")
}

// RenamesAndDeletes builds a repo whose history contains a file rename and a
// file deletion, so some paths exist only in older revisions.
func RenamesAndDeletes(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("old_name.txt", "stable content\n").
		Write("doomed.txt", "temporary\n").
		Commit("add two files").
		Move("old_name.txt", "new_name.txt").
		Commit("rename old_name.txt to new_name.txt").
		Remove("doomed.txt").
		Commit("delete doomed.txt")
}

// TimedHistory builds a repo whose commits land at explicit timestamps, for
// testing date-based ordering and "updated N ago" rendering. The commits are
// intentionally not in chronological order of creation to catch code that
// assumes commit order equals time order.
func TimedHistory(fs billy.Filesystem, rel string) *Builder {
	jan := time.Date(2026, 1, 10, 9, 0, 0, 0, time.UTC)
	mar := time.Date(2026, 3, 20, 14, 30, 0, 0, time.UTC)
	jun := time.Date(2026, 6, 5, 8, 15, 0, 0, time.UTC)

	return NewBareRepo(fs, rel).
		At(jan).Write("f.txt", "a\n").Commit("january").
		At(jun).Write("f.txt", "a\nb\n").Commit("june").
		At(mar).Write("f.txt", "a\nb\nc\n").Commit("march")
}

// LongHistoryCommits is how many commits LongHistory makes.
const LongHistoryCommits = 120

// LongHistory builds a repo with LongHistoryCommits commits on one line, a day
// apart, each appending an entry to a changelog. It gives the history view a
// history several pages long (at 50 commits a page) to scroll and page
// through.
func LongHistory(fs billy.Filesystem, rel string) *Builder {
	b := NewBareRepo(fs, rel).
		At(time.Date(2026, 1, 1, 10, 0, 0, 0, time.UTC)).
		Write("README.md", "# long history\n\na changelog that grows one entry a day\n").
		Write("CHANGELOG.md", "# changelog\n").
		Commit("initial commit")

	log := "# changelog\n"
	for i := 2; i <= LongHistoryCommits; i++ {
		day := time.Date(2026, 1, i, 10, 0, 0, 0, time.UTC)
		log += fmt.Sprintf("- entry %d\n", i)
		b = b.At(day).Write("CHANGELOG.md", log).Commit(fmt.Sprintf("add changelog entry %d", i))
	}
	return b
}

// longReadme is the README LongReadme commits. It lives in its own file
// because it is long and full of code fences, which a Go raw string cannot
// hold.
//
//go:embed testdata/long-readme.md
var longReadme string

// LongReadme builds a repo whose README is several hundred lines of varied
// Markdown (headings, lists, tables, quotes, task lists and fenced code in
// several languages), so the README view has to scroll and its rendering can
// be checked against most of what a real project README uses.
func LongReadme(fs billy.Filesystem, rel string) *Builder {
	return NewBareRepo(fs, rel).
		Write("README.md", longReadme).
		Write("LICENSE", "MIT License\n").
		Write("cmd/lantern/main.go", "package main\n\nfunc main() {}\n").
		Commit("write the README")
}

// FileSize and RenderSize are the configuration's default limits.file_size
// and limits.render_size, for the screens to be tested within: FileKinds'
// big.log is over FileSize.
const (
	FileSize   = 1 << 20
	RenderSize = 256 << 10
)

// FileKindsSubmoduleCommit is the commit FileKinds' submodule is pinned to.
const FileKindsSubmoduleCommit = "0123456789abcdef0123456789abcdef01234567"

// FileKinds builds a repo with one of each kind of file a file viewer has to
// handle: plain text (with tabs, CRLF line endings and a very long line),
// Markdown, an empty file, a binary blob, a file over 1 MiB, a symlink and a
// submodule.
func FileKinds(fs billy.Filesystem, rel string) *Builder {
	long := strings.Repeat("0123456789", 30)
	var big strings.Builder
	for big.Len() <= 1<<20 {
		big.WriteString("this line pads the file past one mebibyte\n")
	}
	return NewBareRepo(fs, rel).
		Write("README.md", "# file kinds\n\none of each kind of file\n").
		Write("src/main.go", "package main\n\nimport \"fmt\"\n\nfunc main() {\n\tfmt.Println(\"hi\")\n}\n").
		Write("src/long.txt", "short line\n"+long+"\nend\n").
		Write("crlf.txt", "first\r\nsecond\r\n").
		Write("docs/guide.md", "# Guide\n\nSome *emphasis* and a list:\n\n- one\n- two\n").
		Write("empty.txt", "").
		Write("image.bin", string([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01, 0x02, 0x03})).
		Write("big.log", big.String()).
		Symlink("link", "src/main.go").
		Submodule("vendor/lib", FileKindsSubmoduleCommit).
		Commit("add one file of each kind")
}

// ChangeKinds builds a repo whose last commit ("change one file of each
// way") changes files every way a diff shows: poem.txt has one line edited in
// the middle and another near the end, gone.txt is deleted, old/name.txt is
// renamed to new/name.txt, added.txt is added, image.bin (binary) is
// rewritten and the vendor/lib submodule moves to another commit. The first
// commit ("write the files") adds them all.
func ChangeKinds(fs billy.Filesystem, rel string) *Builder {
	var poem, edited strings.Builder
	for i := 1; i <= 30; i++ {
		line := fmt.Sprintf("line %d\n", i)
		poem.WriteString(line)
		switch i {
		case 10:
			line = "line 10 edited\n"
		case 25:
			line = "line 25 edited\n"
		}
		edited.WriteString(line)
	}
	name := strings.Repeat("a file that keeps its content when renamed\n", 5)
	return NewBareRepo(fs, rel).
		Write("poem.txt", poem.String()).
		Write("gone.txt", "soon deleted\n").
		Write("old/name.txt", name).
		Write("image.bin", string([]byte{0x89, 'P', 'N', 'G', 0x00, 0x01})).
		Submodule("vendor/lib", ChangeKindsSubmoduleBefore).
		Commit("write the files").
		Write("poem.txt", edited.String()).
		Remove("gone.txt").
		Move("old/name.txt", "new/name.txt").
		Write("added.txt", "new here\n").
		Write("image.bin", string([]byte{0x89, 'P', 'N', 'G', 0x00, 0x02})).
		Submodule("vendor/lib", ChangeKindsSubmoduleAfter).
		Commit("change one file of each way")
}

// The commits ChangeKinds pins its submodule to, before and after.
const (
	ChangeKindsSubmoduleBefore = "1111111111111111111111111111111111111111"
	ChangeKindsSubmoduleAfter  = "2222222222222222222222222222222222222222"
)
