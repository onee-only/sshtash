// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package git_util provides test fixtures for building git repositories on top
// of a billy filesystem (typically an in-memory memfs). It is shared by the
// tests that exercise the git backend and the repo service so the
// fixture-building logic lives in one place.
//
// Two layers are offered:
//
//   - Low-level helpers (InitRepo, InitRepoCommits, InitEmptyRepo,
//     InitBareRepo) for the simplest cases.
//   - A fluent *Builder (NewRepo) for richer scenarios: writing file content,
//     multiple authors, branches, tags, merges, renames and deletes. These are
//     what forge-style features (log, blame, diff, file tree, refs) need to be
//     exercised.
//
// On top of the builder, fixtures.go defines a handful of ready-made named
// fixtures covering common forge situations.
//
// Fixtures live entirely in the supplied filesystem, so they never touch the
// OS and never inherit the host's global git config (e.g. commit.gpgSign),
// which go-git would otherwise read when committing.
package git_util

import (
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"
	billyutil "github.com/go-git/go-billy/v6/util"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/config"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// Author identifies a commit author/committer. The zero Author falls back to
// DefaultAuthor so callers only set it when a scenario cares about identity
// (e.g. blame attribution).
type Author struct {
	Name  string
	Email string
}

// DefaultAuthor is used whenever a commit does not specify one.
var DefaultAuthor = Author{Name: "Test", Email: "test@example.com"}

// Commit describes a single empty commit to create in a fixture repository.
// It remains for the simple InitRepoCommits path; richer commits are built
// through the Builder.
type Commit struct {
	// Message is the commit message; its first line becomes the subject.
	Message string
	// When is the author/committer timestamp.
	When time.Time
}

// InitRepo creates a non-bare repository at the path rel inside fs and makes a
// single empty commit with the given message and time. It is the common case
// and a thin wrapper over InitRepoCommits.
func InitRepo(t *testing.T, fs billy.Filesystem, rel, msg string, when time.Time) {
	t.Helper()
	InitRepoCommits(t, fs, rel, Commit{Message: msg, When: when})
}

// InitRepoCommits creates a non-bare repository at the path rel inside fs and
// applies the given empty commits in order. At least one commit should be
// provided; callers that want an empty repository can use InitEmptyRepo.
func InitRepoCommits(t *testing.T, fs billy.Filesystem, rel string, commits ...Commit) {
	t.Helper()

	gr := initRepo(t, fs, rel)
	wt := worktreeOf(t, gr, rel)
	for i, c := range commits {
		sig := signature(DefaultAuthor, c.When)
		if _, err := wt.Commit(c.Message, &gogit.CommitOptions{
			AllowEmptyCommits: true,
			Author:            sig,
			Committer:         sig,
		}); err != nil {
			t.Fatalf("Commit %d (%s): %v", i, rel, err)
		}
	}
}

// InitEmptyRepo creates a non-bare repository at rel with no commits (a freshly
// initialised working tree, so HEAD does not resolve to a commit).
func InitEmptyRepo(t *testing.T, fs billy.Filesystem, rel string) {
	t.Helper()
	initRepo(t, fs, rel)
}

// InitBareRepo creates a bare repository at the path rel inside fs.
func InitBareRepo(t *testing.T, fs billy.Filesystem, rel string) {
	t.Helper()

	dotgit, err := chroot(fs, rel)
	if err != nil {
		t.Fatalf("chroot %s: %v", rel, err)
	}
	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	if _, err := gogit.Init(storer); err != nil {
		t.Fatalf("Init bare %s: %v", rel, err)
	}
}

// Builder incrementally constructs a non-bare repository at rel inside fs. Each
// mutating method returns the Builder so calls can be chained. All methods fail
// the test immediately on error via t.Fatalf, so a scenario reads as a linear
// script. The resulting *gogit.Repository is available via Repository.
type Builder struct {
	t    *testing.T
	fs   billy.Filesystem
	rel  string
	gr   *gogit.Repository
	wt   *gogit.Worktree
	when time.Time // advances automatically between commits
}

// NewRepo starts a Builder for a non-bare repository at rel inside fs. The
// initial commit clock is a fixed instant so fixtures are deterministic; it
// advances by one minute per commit unless overridden with At.
func NewRepo(t *testing.T, fs billy.Filesystem, rel string) *Builder {
	t.Helper()
	gr := initRepo(t, fs, rel)
	return &Builder{
		t:    t,
		fs:   fs,
		rel:  rel,
		gr:   gr,
		wt:   worktreeOf(t, gr, rel),
		when: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
}

// Repository returns the underlying go-git repository.
func (b *Builder) Repository() *gogit.Repository { return b.gr }

// Worktree returns the underlying go-git worktree.
func (b *Builder) Worktree() *gogit.Worktree { return b.wt }

// At pins the timestamp used for the next commit. Without it, each commit is
// one minute after the previous one.
func (b *Builder) At(when time.Time) *Builder {
	b.when = when
	return b
}

// Write stages a file with the given content, creating parent directories as
// needed. It does not commit; call Commit to persist.
func (b *Builder) Write(path, content string) *Builder {
	b.t.Helper()
	wtfs := b.wt.Filesystem()
	if dir := dirOf(path); dir != "" {
		if err := wtfs.MkdirAll(dir, 0o755); err != nil {
			b.t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if err := billyutil.WriteFile(wtfs, path, []byte(content), 0o644); err != nil {
		b.t.Fatalf("write %s: %v", path, err)
	}
	if _, err := b.wt.Add(path); err != nil {
		b.t.Fatalf("add %s: %v", path, err)
	}
	return b
}

// Remove deletes a tracked file and stages the deletion.
func (b *Builder) Remove(path string) *Builder {
	b.t.Helper()
	if _, err := b.wt.Remove(path); err != nil {
		b.t.Fatalf("remove %s: %v", path, err)
	}
	return b
}

// Move renames a tracked file, staging the rename.
func (b *Builder) Move(from, to string) *Builder {
	b.t.Helper()
	if dir := dirOf(to); dir != "" {
		if err := b.wt.Filesystem().MkdirAll(dir, 0o755); err != nil {
			b.t.Fatalf("mkdir %s: %v", dir, err)
		}
	}
	if _, err := b.wt.Move(from, to); err != nil {
		b.t.Fatalf("move %s -> %s: %v", from, to, err)
	}
	return b
}

// Commit records the staged changes as a commit by DefaultAuthor. The returned
// Builder allows chaining; use CommitBy to attribute to a specific author.
func (b *Builder) Commit(msg string) *Builder {
	return b.CommitBy(msg, DefaultAuthor)
}

// CommitBy records the staged changes as a commit by the given author (useful
// for blame attribution tests).
func (b *Builder) CommitBy(msg string, author Author) *Builder {
	b.t.Helper()
	sig := signature(author, b.when)
	if _, err := b.wt.Commit(msg, &gogit.CommitOptions{
		Author:    sig,
		Committer: sig,
	}); err != nil {
		b.t.Fatalf("commit %q: %v", msg, err)
	}
	b.when = b.when.Add(time.Minute)
	return b
}

// Head returns the hash HEAD currently points at.
func (b *Builder) Head() plumbing.Hash {
	b.t.Helper()
	ref, err := b.gr.Head()
	if err != nil {
		b.t.Fatalf("head: %v", err)
	}
	return ref.Hash()
}

// DefaultBranch returns the short name of the branch HEAD currently points at.
// It is used instead of hard-coding "master"/"main" so fixtures track whatever
// go-git initialises the repository with.
func (b *Builder) DefaultBranch() string {
	b.t.Helper()
	ref, err := b.gr.Head()
	if err != nil {
		b.t.Fatalf("head: %v", err)
	}
	if !ref.Name().IsBranch() {
		b.t.Fatalf("HEAD is not on a branch: %s", ref.Name())
	}
	return ref.Name().Short()
}

// Branch creates a new branch at the current HEAD and checks it out so that
// subsequent commits land on it.
func (b *Builder) Branch(name string) *Builder {
	b.t.Helper()
	if err := b.wt.Checkout(&gogit.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName(name),
		Create: true,
	}); err != nil {
		b.t.Fatalf("create branch %s: %v", name, err)
	}
	return b
}

// Checkout switches to an existing branch so later commits land on it.
func (b *Builder) Checkout(name string) *Builder {
	b.t.Helper()
	if err := b.wt.Checkout(&gogit.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName(name),
	}); err != nil {
		b.t.Fatalf("checkout %s: %v", name, err)
	}
	return b
}

// Tag creates a lightweight tag at the current HEAD.
func (b *Builder) Tag(name string) *Builder {
	b.t.Helper()
	if _, err := b.gr.CreateTag(name, b.Head(), nil); err != nil {
		b.t.Fatalf("tag %s: %v", name, err)
	}
	return b
}

// AnnotatedTag creates an annotated tag at the current HEAD with a message.
func (b *Builder) AnnotatedTag(name, msg string) *Builder {
	b.t.Helper()
	if _, err := b.gr.CreateTag(name, b.Head(), &gogit.CreateTagOptions{
		Tagger:  signature(DefaultAuthor, b.when),
		Message: msg,
	}); err != nil {
		b.t.Fatalf("annotated tag %s: %v", name, err)
	}
	return b
}

// initRepo initialises a non-bare repository at rel and returns it. Signing is
// disabled so commits do not depend on the host's git config.
func initRepo(t *testing.T, fs billy.Filesystem, rel string) *gogit.Repository {
	t.Helper()

	worktree, err := chroot(fs, rel)
	if err != nil {
		t.Fatalf("chroot %s: %v", rel, err)
	}
	dotgit, err := worktree.Chroot(gogit.GitDirName)
	if err != nil {
		t.Fatalf("chroot .git: %v", err)
	}

	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	gr, err := gogit.Init(storer, gogit.WithWorkTree(worktree))
	if err != nil {
		t.Fatalf("Init %s: %v", rel, err)
	}
	disableSigning(t, gr)
	return gr
}

// worktreeOf returns the worktree of gr, failing the test on error.
func worktreeOf(t *testing.T, gr *gogit.Repository, rel string) *gogit.Worktree {
	t.Helper()
	wt, err := gr.Worktree()
	if err != nil {
		t.Fatalf("Worktree %s: %v", rel, err)
	}
	return wt
}

// signature builds a go-git signature from an Author (falling back to
// DefaultAuthor) and a timestamp.
func signature(a Author, when time.Time) *object.Signature {
	if a.Name == "" {
		a.Name = DefaultAuthor.Name
	}
	if a.Email == "" {
		a.Email = DefaultAuthor.Email
	}
	return &object.Signature{Name: a.Name, Email: a.Email, When: when}
}

// dirOf returns the directory portion of a forward-slash path, or "" if there
// is none.
func dirOf(path string) string {
	for i := len(path) - 1; i >= 0; i-- {
		if path[i] == '/' {
			return path[:i]
		}
	}
	return ""
}

// chroot mkdir-ps rel in fs and returns a filesystem rooted at it.
func chroot(fs billy.Filesystem, rel string) (billy.Filesystem, error) {
	if err := fs.MkdirAll(rel, 0o755); err != nil {
		return nil, err
	}
	return fs.Chroot(rel)
}

// disableSigning writes commit.gpgSign=false into the repository's local
// config. go-git merges system/global/local config when committing (with
// local winning), and the Auto config loader it registers by default would
// otherwise pick up the host's global commit.gpgSign=true.
func disableSigning(t *testing.T, gr *gogit.Repository) {
	t.Helper()
	cfg, err := gr.Config()
	if err != nil {
		t.Fatalf("Config: %v", err)
	}
	cfg.Commit.GpgSign = config.NewOptBool(false)
	if err := gr.SetConfig(cfg); err != nil {
		t.Fatalf("SetConfig: %v", err)
	}
}
