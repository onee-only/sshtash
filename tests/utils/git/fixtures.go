// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git_util

import (
	_ "embed"
	"errors"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"time"

	"github.com/go-git/go-billy/v6"
	billyutil "github.com/go-git/go-billy/v6/util"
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
// the same file, so blame has something non-trivial to attribute.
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
// branch, producing a real (non fast-forward) merge commit for first-parent log
// / merge rendering.
//
// This scenario is the package's one special case: it is built with the git CLI
// on the OS temp filesystem and copied into fs, because go-git cannot create a
// true merge commit. See BuildMergedRepo. Unlike the other scenarios it does
// not return a *Builder; open the repository under rel to inspect it.
func Merged(fs billy.Filesystem, rel string) error {
	return BuildMergedRepo(fs, rel)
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
// file deletion, for diff and history-following across path changes.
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

// Binary builds a repo containing a non-text blob alongside a text file, so
// diff/blame code paths that must detect and skip binary content are covered.
func Binary(fs billy.Filesystem, rel string) *Builder {
	// A short byte sequence with a NUL, which git treats as binary.
	blob := string([]byte{0x00, 0x01, 0x02, 0xff, 0x00, 'B', 'I', 'N'})
	return NewBareRepo(fs, rel).
		Write("notes.txt", "readable\n").
		Write("asset.bin", blob).
		Commit("add text and binary")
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

// Merge fixtures are the one special case that does not use the go-git Builder.
// go-git (v6 beta) only fast-forwards, so it cannot produce a real merge commit
// with two parents and a merged tree. Instead these fixtures build the whole
// repository on the OS temp filesystem using the real `git` command line, then
// copy the finished repository (working tree and .git) into the caller's billy
// filesystem. This keeps the merge semantics faithful to git while leaving the
// rest of the package working purely in-memory.

// ErrGitUnavailable is returned by merge fixtures when the git binary is not on
// PATH. Tests treat it as a skip condition.
var ErrGitUnavailable = errors.New("git_util: git CLI not available")

// mergeClock is the fixed base time for merge fixtures so their commit
// timestamps are deterministic. Each git invocation advances it by one minute.
var mergeClock = time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC)

// BuildMergedRepo creates, on the OS temp filesystem, a repository whose history
// contains a real (non fast-forward) merge commit, then copies it into fs at
// rel. The layout is:
//
//	base         base.txt
//	feature      login.go          (branched from base)
//	base         base.txt updated  (base moves on, so the branches diverge)
//	base         merge commit      (feature merged back with --no-ff)
//
// HEAD is left on the default branch pointing at the merge commit. The finished
// repository is cloned into a bare one before being copied into fs, so its
// on-disk layout matches what a forge serves (as the Builder fixtures also do).
// The git CLI is required; ErrGitUnavailable is returned (wrapped) if missing.
func BuildMergedRepo(fs billy.Filesystem, rel string) error {
	if err := requireGit(); err != nil {
		return err
	}

	dir, err := os.MkdirTemp("", "sshtash-merge-fixture-*")
	if err != nil {
		return fmt.Errorf("git_util: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(dir) }()

	g := newGitRunner(dir)

	g.run("init", "-q")
	g.run("config", "commit.gpgSign", "false")
	g.run("config", "user.name", DefaultAuthor.Name)
	g.run("config", "user.email", DefaultAuthor.Email)

	base := g.currentBranch()

	g.writeFile("base.txt", "base\n")
	g.commit("base", "base.txt")

	g.run("checkout", "-q", "-b", "feature/login")
	g.writeFile("login.go", "package login\n")
	g.commit("implement login", "login.go")

	g.run("checkout", "-q", base)
	g.writeFile("base.txt", "base\nmain moved on\n")
	g.commit("move main", "base.txt")

	// --no-ff forces a merge commit even when a fast-forward is possible.
	g.commitMerge("feature/login", "merge feature/login")

	if g.err != nil {
		return g.err
	}

	// Clone the built repository into a bare one and copy that, so the fixture
	// is served as a bare repository like the rest.
	bareDir, err := os.MkdirTemp("", "sshtash-merge-fixture-bare-*")
	if err != nil {
		return fmt.Errorf("git_util: temp dir: %w", err)
	}
	defer func() { _ = os.RemoveAll(bareDir) }()

	g.run("clone", "--bare", "-q", dir, bareDir)
	if g.err != nil {
		return g.err
	}
	return copyTreeIntoBilly(bareDir, fs, rel)
}

// requireGit reports whether the git binary is on PATH.
func requireGit() error {
	if _, err := exec.LookPath("git"); err != nil {
		return fmt.Errorf("%w: %w", ErrGitUnavailable, err)
	}
	return nil
}

// gitRunner runs git commands in a working directory with deterministic,
// isolated identity/date environment so fixtures never depend on the host's
// git config and always produce stable commits. The first error is recorded
// and short-circuits later commands, mirroring the Builder's style.
type gitRunner struct {
	dir string
	err error
}

func newGitRunner(dir string) *gitRunner {
	return &gitRunner{dir: dir}
}

// env returns the environment for a git invocation at the current clock,
// pinning author/committer identity and timestamps and neutralising any
// host-level configuration.
func (g *gitRunner) env() []string {
	ts := mergeClock.Format(time.RFC3339)
	return append(os.Environ(),
		"GIT_AUTHOR_NAME="+DefaultAuthor.Name,
		"GIT_AUTHOR_EMAIL="+DefaultAuthor.Email,
		"GIT_COMMITTER_NAME="+DefaultAuthor.Name,
		"GIT_COMMITTER_EMAIL="+DefaultAuthor.Email,
		"GIT_AUTHOR_DATE="+ts,
		"GIT_COMMITTER_DATE="+ts,
		// Isolate from any system/global/XDG config.
		"GIT_CONFIG_NOSYSTEM=1",
		"HOME="+g.dir,
		"XDG_CONFIG_HOME="+g.dir,
		"GIT_TERMINAL_PROMPT=0",
	)
}

// run executes a git command, recording the first error.
func (g *gitRunner) run(args ...string) string {
	if g.err != nil {
		return ""
	}
	cmd := exec.Command("git", args...)
	cmd.Dir = g.dir
	cmd.Env = g.env()
	out, err := cmd.CombinedOutput()
	if err != nil {
		g.err = fmt.Errorf("git %v: %w\n%s", args, err, out)
	}
	return string(out)
}

// commit stages the given paths and records a commit, then advances the clock.
func (g *gitRunner) commit(msg string, paths ...string) {
	g.run(append([]string{"add", "--"}, paths...)...)
	g.run("commit", "-q", "-m", msg)
	mergeClock = mergeClock.Add(time.Minute)
}

// commitMerge merges ref into the current branch with --no-ff, forcing a merge
// commit, then advances the clock.
func (g *gitRunner) commitMerge(ref, msg string) {
	g.run("merge", "--no-ff", "-q", "-m", msg, ref)
	mergeClock = mergeClock.Add(time.Minute)
}

// currentBranch returns the short name of the branch HEAD points at (e.g. the
// default branch chosen by `git init`, which varies with git configuration).
func (g *gitRunner) currentBranch() string {
	out := g.run("symbolic-ref", "--short", "HEAD")
	return trimNewline(out)
}

// writeFile writes content to a path relative to the runner's working
// directory, creating parent directories as needed, recording the first error.
func (g *gitRunner) writeFile(rel, content string) {
	if g.err != nil {
		return
	}
	full := filepath.Join(g.dir, filepath.FromSlash(rel))
	if err := os.MkdirAll(filepath.Dir(full), 0o755); err != nil {
		g.err = fmt.Errorf("mkdir for %s: %w", rel, err)
		return
	}
	if err := os.WriteFile(full, []byte(content), 0o644); err != nil {
		g.err = fmt.Errorf("write %s: %w", rel, err)
	}
}

// copyTreeIntoBilly recursively copies the OS directory srcDir (a complete
// repository, including its .git) into the billy filesystem fs rooted at rel.
func copyTreeIntoBilly(srcDir string, fs billy.Filesystem, rel string) error {
	dst, err := fs.Chroot(rel)
	if err != nil {
		return fmt.Errorf("chroot %s: %w", rel, err)
	}
	if err := fs.MkdirAll(rel, 0o755); err != nil {
		return fmt.Errorf("mkdir %s: %w", rel, err)
	}

	return filepath.Walk(srcDir, func(path string, info os.FileInfo, walkErr error) error {
		if walkErr != nil {
			return walkErr
		}
		relPath, rerr := filepath.Rel(srcDir, path)
		if rerr != nil {
			return rerr
		}
		if relPath == "." {
			return nil
		}
		billyPath := filepath.ToSlash(relPath)
		if info.IsDir() {
			return dst.MkdirAll(billyPath, 0o755)
		}
		if !info.Mode().IsRegular() {
			// Skip symlinks and other special files; fixtures do not use them.
			return nil
		}
		data, readErr := os.ReadFile(path)
		if readErr != nil {
			return readErr
		}
		return billyutil.WriteFile(dst, billyPath, data, info.Mode().Perm())
	})
}

// trimNewline removes a single trailing "\n" or "\r\n" from s.
func trimNewline(s string) string {
	s = trimSuffix(s, "\n")
	s = trimSuffix(s, "\r")
	return s
}

func trimSuffix(s, suffix string) string {
	if len(s) >= len(suffix) && s[len(s)-len(suffix):] == suffix {
		return s[:len(s)-len(suffix)]
	}
	return s
}
