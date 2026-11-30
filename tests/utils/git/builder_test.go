// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git_util

import (
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// These tests exercise the Builder and the low-level Init* helpers directly.
// The ready-made fixtures in fixtures.go are thin compositions of these
// methods, so once the building blocks are trusted the fixtures do not need
// their own smoke tests.

// mustBuild asserts the Builder completed without error and returns it, so the
// error-returning API reads like the old t.Fatalf-based one inside tests.
func mustBuild(t *testing.T, b *Builder) *Builder {
	t.Helper()
	if err := b.Err(); err != nil {
		t.Fatalf("build: %v", err)
	}
	return b
}

// openRepo opens the non-bare repository stored at rel inside the billy
// filesystem fs.
//
//nolint:unparam // rel mirrors the fixture-building API; tests happen to use one path.
func openRepo(t *testing.T, fs billy.Filesystem, rel string) *gogit.Repository {
	t.Helper()
	worktree, err := fs.Chroot(rel)
	if err != nil {
		t.Fatalf("chroot %s: %v", rel, err)
	}
	dotgit, err := worktree.Chroot(gogit.GitDirName)
	if err != nil {
		t.Fatalf("chroot .git: %v", err)
	}
	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	repo, err := gogit.Open(storer, worktree)
	if err != nil {
		t.Fatalf("open %s: %v", rel, err)
	}
	return repo
}

// openBareRepo opens a bare repository at rel (storage directly at rel, no
// working tree), the layout NewBareRepo produces.
func openBareRepo(t *testing.T, fs billy.Filesystem, rel string) *gogit.Repository {
	t.Helper()
	dotgit, err := fs.Chroot(rel)
	if err != nil {
		t.Fatalf("chroot %s: %v", rel, err)
	}
	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	repo, err := gogit.Open(storer, nil)
	if err != nil {
		t.Fatalf("open bare %s: %v", rel, err)
	}
	return repo
}

// commitsFrom returns the commit messages reachable from the given hash, newest
// first.
func commitsFrom(t *testing.T, repo *gogit.Repository, from plumbing.Hash) []string {
	t.Helper()
	iter, err := repo.Log(&gogit.LogOptions{From: from})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	var msgs []string
	_ = iter.ForEach(func(c *object.Commit) error {
		msgs = append(msgs, c.Message)
		return nil
	})
	return msgs
}

// treeFiles returns the set of file paths in the tree of the commit at hash.
func treeFiles(t *testing.T, repo *gogit.Repository, hash plumbing.Hash) map[string]bool {
	t.Helper()
	commit, err := repo.CommitObject(hash)
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	tree, err := commit.Tree()
	if err != nil {
		t.Fatalf("Tree: %v", err)
	}
	files := map[string]bool{}
	_ = tree.Files().ForEach(func(f *object.File) error {
		files[f.Name] = true
		return nil
	})
	return files
}

func TestBuilderWriteAndCommit(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("a.txt", "a\n").
		Write("dir/b.txt", "b\n").
		Commit("first"))

	files := treeFiles(t, b.Repository(), b.Head())
	if !files["a.txt"] || !files["dir/b.txt"] {
		t.Fatalf("expected a.txt and dir/b.txt in tree, got %v", files)
	}
	if len(files) != 2 {
		t.Fatalf("tree has %d files, want 2", len(files))
	}

	if msgs := commitsFrom(t, b.Repository(), b.Head()); len(msgs) != 1 || msgs[0] != "first" {
		t.Fatalf("log = %v, want [first]", msgs)
	}
}

func TestBuilderCommitAdvancesClock(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "1\n").
		Commit("one").
		Write("f.txt", "2\n").
		Commit("two"))

	iter, err := b.Repository().Log(&gogit.LogOptions{From: b.Head()})
	if err != nil {
		t.Fatalf("log: %v", err)
	}
	var times []time.Time
	_ = iter.ForEach(func(c *object.Commit) error {
		times = append(times, c.Author.When)
		return nil
	})
	if len(times) != 2 {
		t.Fatalf("got %d commits, want 2", len(times))
	}
	// Log is newest-first, so times[0] (two) is one minute after times[1] (one).
	if diff := times[0].Sub(times[1]); diff != time.Minute {
		t.Fatalf("commit time gap = %v, want 1m", diff)
	}
}

func TestBuilderAt(t *testing.T) {
	when := time.Date(2020, 5, 4, 3, 2, 1, 0, time.UTC)
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		At(when).
		Write("f.txt", "x\n").
		Commit("pinned"))

	commit, err := b.Repository().CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if !commit.Author.When.Equal(when) {
		t.Fatalf("author time = %v, want %v", commit.Author.When, when)
	}
}

func TestBuilderCommitBy(t *testing.T) {
	alice := Author{Name: "Alice", Email: "alice@example.com"}
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "x\n").
		CommitBy("by alice", alice))

	commit, err := b.Repository().CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if commit.Author.Name != "Alice" || commit.Author.Email != "alice@example.com" {
		t.Fatalf("author = %s <%s>, want Alice", commit.Author.Name, commit.Author.Email)
	}
}

func TestBuilderDefaultAuthor(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "x\n").
		Commit("default"))

	commit, err := b.Repository().CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if commit.Author.Name != DefaultAuthor.Name || commit.Author.Email != DefaultAuthor.Email {
		t.Fatalf("author = %s <%s>, want default", commit.Author.Name, commit.Author.Email)
	}
}

func TestBuilderRemove(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("keep.txt", "k\n").
		Write("gone.txt", "g\n").
		Commit("add two").
		Remove("gone.txt").
		Commit("remove one"))

	files := treeFiles(t, b.Repository(), b.Head())
	if !files["keep.txt"] {
		t.Error("keep.txt should remain")
	}
	if files["gone.txt"] {
		t.Error("gone.txt should be removed")
	}
}

func TestBuilderMove(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("old.txt", "content\n").
		Commit("add").
		Move("old.txt", "nested/new.txt").
		Commit("rename"))

	files := treeFiles(t, b.Repository(), b.Head())
	if !files["nested/new.txt"] {
		t.Error("nested/new.txt should exist after move")
	}
	if files["old.txt"] {
		t.Error("old.txt should be gone after move")
	}
}

func TestBuilderBlameAttribution(t *testing.T) {
	alice := Author{Name: "Alice", Email: "alice@example.com"}
	bob := Author{Name: "Bob", Email: "bob@example.com"}

	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("poem.txt", "one\ntwo\nthree\n").
		CommitBy("alice", alice).
		Write("poem.txt", "one\ntwo edited\nthree\n").
		CommitBy("bob", bob))

	commit, err := b.Repository().CommitObject(b.Head())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	bl, err := gogit.Blame(commit, "poem.txt")
	if err != nil {
		t.Fatalf("Blame: %v", err)
	}
	if len(bl.Lines) != 3 {
		t.Fatalf("blame lines = %d, want 3", len(bl.Lines))
	}
	if bl.Lines[0].AuthorName != "Alice" {
		t.Errorf("line 1 author = %q, want Alice", bl.Lines[0].AuthorName)
	}
	if bl.Lines[1].AuthorName != "Bob" {
		t.Errorf("line 2 author = %q, want Bob", bl.Lines[1].AuthorName)
	}
}

func TestBuilderBranchAndCheckout(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("base.txt", "base\n").
		Commit("base"))

	base := b.DefaultBranch()

	mustBuild(t, b.Branch("feature").
		Write("feature.txt", "f\n").
		Commit("on feature"))

	// The feature tip has feature.txt; the base branch does not.
	repo := b.Repository()
	featureFiles := treeFiles(t, repo, b.Head())
	if !featureFiles["feature.txt"] {
		t.Error("feature branch should contain feature.txt")
	}

	mustBuild(t, b.Checkout(base))
	baseFiles := treeFiles(t, repo, b.Head())
	if baseFiles["feature.txt"] {
		t.Error("base branch should not contain feature.txt")
	}

	branches := map[string]bool{}
	iter, err := repo.Branches()
	if err != nil {
		t.Fatalf("Branches: %v", err)
	}
	_ = iter.ForEach(func(ref *plumbing.Reference) error {
		branches[ref.Name().Short()] = true
		return nil
	})
	if !branches["feature"] || !branches[base] {
		t.Fatalf("expected feature and %s branches, got %v", base, branches)
	}
}

func TestBuilderDefaultBranch(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "x\n").
		Commit("init"))

	head, err := b.Repository().Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if got := b.DefaultBranch(); got != head.Name().Short() {
		t.Fatalf("DefaultBranch = %q, want %q", got, head.Name().Short())
	}
}

func TestBuilderLightweightTag(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "x\n").
		Commit("release").
		Tag("v1.0.0"))

	repo := b.Repository()
	ref, err := repo.Tag("v1.0.0")
	if err != nil {
		t.Fatalf("Tag v1.0.0: %v", err)
	}
	if ref.Hash() != b.Head() {
		t.Errorf("lightweight tag points at %s, want HEAD %s", ref.Hash(), b.Head())
	}
	// A lightweight tag has no tag object.
	if _, err := repo.TagObject(ref.Hash()); err == nil {
		t.Error("lightweight tag should not resolve to a tag object")
	}
}

func TestBuilderAnnotatedTag(t *testing.T) {
	b := mustBuild(t, NewRepo(memfs.New(), "repo").
		Write("f.txt", "x\n").
		Commit("release").
		AnnotatedTag("v2.0.0", "second release\n"))

	repo := b.Repository()
	ref, err := repo.Tag("v2.0.0")
	if err != nil {
		t.Fatalf("Tag v2.0.0: %v", err)
	}
	tagObj, err := repo.TagObject(ref.Hash())
	if err != nil {
		t.Fatalf("annotated tag should resolve to a tag object: %v", err)
	}
	if tagObj.Message != "second release\n" {
		t.Errorf("tag message = %q, want %q", tagObj.Message, "second release\n")
	}
	if tagObj.Target != b.Head() {
		t.Errorf("tag target = %s, want HEAD %s", tagObj.Target, b.Head())
	}
}

func TestInitRepo(t *testing.T) {
	fs := memfs.New()
	when := time.Date(2026, 2, 3, 4, 5, 6, 0, time.UTC)
	if err := InitRepo(fs, "repo", "only commit", when); err != nil {
		t.Fatalf("InitRepo: %v", err)
	}

	repo := openRepo(t, fs, "repo")
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if commit.Message != "only commit" {
		t.Errorf("message = %q, want %q", commit.Message, "only commit")
	}
	if !commit.Author.When.Equal(when) {
		t.Errorf("author time = %v, want %v", commit.Author.When, when)
	}
}

func TestInitRepoCommits(t *testing.T) {
	fs := memfs.New()
	t0 := time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC)
	if err := InitRepoCommits(fs, "repo",
		Commit{Message: "one", When: t0},
		Commit{Message: "two", When: t0.Add(time.Hour)},
		Commit{Message: "three", When: t0.Add(2 * time.Hour)},
	); err != nil {
		t.Fatalf("InitRepoCommits: %v", err)
	}

	repo := openRepo(t, fs, "repo")
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	if msgs := commitsFrom(t, repo, head.Hash()); len(msgs) != 3 {
		t.Fatalf("got %d commits, want 3: %v", len(msgs), msgs)
	}
}

func TestInitEmptyRepo(t *testing.T) {
	fs := memfs.New()
	if err := InitEmptyRepo(fs, "repo"); err != nil {
		t.Fatalf("InitEmptyRepo: %v", err)
	}

	repo := openRepo(t, fs, "repo")
	if _, err := repo.Head(); err == nil {
		t.Error("empty repo HEAD should not resolve to a commit")
	}
}

func TestInitBareRepo(t *testing.T) {
	fs := memfs.New()
	if err := InitBareRepo(fs, "repo"); err != nil {
		t.Fatalf("InitBareRepo: %v", err)
	}

	worktree, err := fs.Chroot("repo")
	if err != nil {
		t.Fatalf("chroot: %v", err)
	}
	storer := filesystem.NewStorage(worktree, cache.NewObjectLRUDefault())
	repo, err := gogit.Open(storer, nil)
	if err != nil {
		t.Fatalf("open bare: %v", err)
	}
	cfg, err := repo.Config()
	if err != nil {
		t.Fatalf("Config: %v", err)
	}
	if !cfg.Core.IsBare {
		t.Error("repository should be bare")
	}
}

// TestCommitMerge checks the Merged fixture's merge commit: two parents, the
// default branch's and the feature's, and a tree holding both sides.
func TestCommitMerge(t *testing.T) {
	fs := memfs.New()
	mustBuild(t, Merged(fs, "repo"))

	repo := openBareRepo(t, fs, "repo")
	head, err := repo.Head()
	if err != nil {
		t.Fatalf("Head: %v", err)
	}
	commit, err := repo.CommitObject(head.Hash())
	if err != nil {
		t.Fatalf("CommitObject: %v", err)
	}
	if commit.NumParents() != 2 {
		t.Fatalf("merge commit parents = %d, want 2", commit.NumParents())
	}
	for i, want := range []string{"move main", "implement login"} {
		parent, err := commit.Parent(i)
		if err != nil {
			t.Fatalf("Parent(%d): %v", i, err)
		}
		if parent.Message != want {
			t.Errorf("parent %d = %q, want %q", i, parent.Message, want)
		}
	}
	if !head.Name().IsBranch() || head.Name().Short() == "feature/login" {
		t.Errorf("HEAD = %s, want the default branch", head.Name())
	}

	// The merged tree contains files from both the base and feature branches.
	files := treeFiles(t, repo, head.Hash())
	if !files["base.txt"] || !files["login.go"] {
		t.Fatalf("merged tree = %v, want base.txt and login.go", files)
	}
}

// TestBuilderIgnoresHostConfig checks the host's global and system git
// config are not read: signing asked for there, commits and annotated tags
// are made unsigned, by DefaultAuthor, and the repositories' own config
// says nothing of signing, only whether it is bare.
func TestBuilderIgnoresHostConfig(t *testing.T) {
	host := filepath.Join(t.TempDir(), "gitconfig")
	body := "[user]\n\tname = Host\n\temail = host@example.org\n[commit]\n\tgpgSign = true\n[tag]\n\tgpgSign = true\n"
	if err := os.WriteFile(host, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("GIT_CONFIG_GLOBAL", host)
	t.Setenv("GIT_CONFIG_SYSTEM", host)
	t.Setenv("GIT_CONFIG_NOSYSTEM", "")

	for name, b := range map[string]*Builder{
		"repo": NewRepo(memfs.New(), "repo"),
		"bare": NewBareRepo(memfs.New(), "repo"),
	} {
		b = mustBuild(t, b.Write("a.txt", "a\n").Commit("first").AnnotatedTag("v1", "release\n"))
		c, err := b.Repository().CommitObject(b.Head())
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if c.Signature != "" || c.Author.Name != DefaultAuthor.Name {
			t.Errorf("%s: commit by %s, signed %q", name, c.Author.Name, c.Signature)
		}
		ref, err := b.Repository().Tag("v1")
		if err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		tag, err := b.Repository().TagObject(ref.Hash())
		if err != nil || tag.Signature != "" {
			t.Errorf("%s: tag %v, signed %q", name, err, tag.Signature)
		}
		local, err := b.Repository().Config()
		if err != nil || local.Commit.GpgSign.IsSet() || local.Core.IsBare != (name == "bare") {
			t.Errorf("%s: local config %v, commit.gpgSign set %v, bare %v", name, err, local.Commit.GpgSign.IsSet(), local.Core.IsBare)
		}
	}
}
