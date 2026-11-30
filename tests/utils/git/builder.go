// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package git_util builds git repositories on top of a billy filesystem
// (typically an in-memory memfs), for the tests and for the stub that runs the
// app without a real repository root.
//
// Nothing here depends on the testing package: every operation reports failure
// through a returned error (recorded on the Builder and surfaced by Err), so the
// same fixtures work in tests and at runtime.
//
// Two layers are offered:
//
//   - Helpers (InitRepo, InitRepoCommits, InitEmptyRepo, InitBareRepo) for a
//     repository of empty commits, or none.
//   - A fluent *Builder (NewRepo, NewBareRepo) for file content, several
//     authors, branches, tags, merges, renames and deletes.
//
// fixtures.go composes the Builder into ready-made repositories.
//
// Fixtures live entirely in the supplied filesystem, so they never touch the
// OS. Nor do they inherit the host's global or system git config (e.g.
// commit.gpgSign), which go-git reads when committing and tagging: the
// package registers go-git's config loader plugin with an empty config, for
// the whole process, before anything asks for it.
package git_util

import (
	"fmt"
	"path"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	billyutil "github.com/go-git/go-billy/v6/util"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/storage/filesystem"
	"github.com/go-git/go-git/v6/x/plugin"
	xconfig "github.com/go-git/go-git/v6/x/plugin/config"
)

// The global and system git config, as go-git loads them for commits and
// tags, are empty: go-git's default loader would read the host's. The
// loader freezes once asked, so it is replaced as the package starts.
func init() {
	err := plugin.Register(plugin.ConfigLoader(), func() plugin.ConfigSource { return xconfig.NewEmpty() })
	if err != nil {
		panic(fmt.Sprintf("git_util: the config loader: %v", err))
	}
}

// Author identifies a commit author/committer. The zero Author falls back to
// DefaultAuthor, so callers only set it when a scenario cares about identity.
type Author struct {
	Name  string
	Email string
}

// DefaultAuthor is used whenever a commit does not specify one.
var DefaultAuthor = Author{Name: "Test", Email: "test@example.com"}

// Commit describes a single empty commit for InitRepoCommits. Commits with
// content are made through the Builder.
type Commit struct {
	// Message is the commit message; its first line becomes the subject.
	Message string
	// When is the author/committer timestamp.
	When time.Time
}

// InitRepo creates a non-bare repository at the path rel inside fs and makes a
// single empty commit with the given message and time. It is the common case
// and a thin wrapper over InitRepoCommits.
func InitRepo(fs billy.Filesystem, rel, msg string, when time.Time) error {
	return InitRepoCommits(fs, rel, Commit{Message: msg, When: when})
}

// InitRepoCommits creates a non-bare repository at the path rel inside fs and
// applies the given empty commits in order. At least one commit should be
// provided; callers that want an empty repository can use InitEmptyRepo.
func InitRepoCommits(fs billy.Filesystem, rel string, commits ...Commit) error {
	gr, err := initRepo(fs, rel)
	if err != nil {
		return err
	}
	wt, err := gr.Worktree()
	if err != nil {
		return fmt.Errorf("worktree %s: %w", rel, err)
	}
	for i, c := range commits {
		sig := signature(DefaultAuthor, c.When)
		if _, err := wt.Commit(c.Message, &gogit.CommitOptions{
			AllowEmptyCommits: true,
			Author:            sig,
			Committer:         sig,
		}); err != nil {
			return fmt.Errorf("commit %d (%s): %w", i, rel, err)
		}
	}
	return nil
}

// InitEmptyRepo creates a non-bare repository at rel with no commits (a freshly
// initialised working tree, so HEAD does not resolve to a commit).
func InitEmptyRepo(fs billy.Filesystem, rel string) error {
	_, err := initRepo(fs, rel)
	return err
}

// InitBareRepo creates a bare repository at the path rel inside fs.
func InitBareRepo(fs billy.Filesystem, rel string) error {
	dotgit, err := chroot(fs, rel)
	if err != nil {
		return fmt.Errorf("chroot %s: %w", rel, err)
	}
	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	if _, err := gogit.Init(storer); err != nil {
		return fmt.Errorf("init bare %s: %w", rel, err)
	}
	return nil
}

// Builder incrementally constructs a repository at rel inside fs. Each mutating
// method returns the Builder so calls can be chained. Operations are
// best-effort: the first error is recorded and stops later steps from doing
// work, and is surfaced by Err (or by accessors like Head). A scenario thus
// reads as a linear script with a single error check at the end.
//
// A Builder may back either a non-bare repository (NewRepo) or a bare one
// (NewBareRepo). The staging/commit API is identical: a bare Builder commits
// through a throwaway in-memory working tree, so only the bare storage at rel
// is kept.
type Builder struct {
	fs   billy.Filesystem
	rel  string
	gr   *gogit.Repository
	wt   *gogit.Worktree
	when time.Time // advances automatically between commits
	err  error
}

// NewRepo starts a Builder for a non-bare repository at rel inside fs. The
// initial commit clock is a fixed instant so fixtures are deterministic; it
// advances by one minute per commit unless overridden with At. A failure to
// initialise the repository is recorded and surfaced by Err.
func NewRepo(fs billy.Filesystem, rel string) *Builder {
	return newBuilder(fs, rel, initRepo)
}

// NewBareRepo starts a Builder for a bare repository at rel inside fs. The
// repository's git storage lives directly at rel (a bare layout, as a forge
// serves), while the Builder stages and commits through a throwaway in-memory
// working tree. Only the bare storage is kept. In every other respect it
// behaves exactly like NewRepo.
func NewBareRepo(fs billy.Filesystem, rel string) *Builder {
	return newBuilder(fs, rel, initBareRepoWorktree)
}

// newBuilder starts a Builder over the repository init creates at rel.
func newBuilder(fs billy.Filesystem, rel string, init func(billy.Filesystem, string) (*gogit.Repository, error)) *Builder {
	b := &Builder{
		fs:   fs,
		rel:  rel,
		when: time.Date(2026, 1, 1, 12, 0, 0, 0, time.UTC),
	}
	gr, err := init(fs, rel)
	if err != nil {
		b.err = err
		return b
	}
	wt, err := gr.Worktree()
	if err != nil {
		b.err = fmt.Errorf("worktree %s: %w", rel, err)
		return b
	}
	b.gr = gr
	b.wt = wt
	return b
}

// Err returns the first error encountered while building, or nil. Callers
// should check it once after the final chained method.
func (b *Builder) Err() error { return b.err }

// Repository returns the underlying go-git repository (nil if building failed
// before it was created).
func (b *Builder) Repository() *gogit.Repository { return b.gr }

// Worktree returns the underlying go-git worktree (nil if building failed
// before it was created).
func (b *Builder) Worktree() *gogit.Worktree { return b.wt }

// At pins the timestamp used for the next commit. Without it, each commit is
// one minute after the previous one.
func (b *Builder) At(when time.Time) *Builder {
	if b.err != nil {
		return b
	}
	b.when = when
	return b
}

// Write stages a file with the given content, creating parent directories as
// needed. It does not commit; call Commit to persist.
func (b *Builder) Write(path, content string) *Builder {
	if !b.mkdirFor(path) {
		return b
	}
	if err := billyutil.WriteFile(b.wt.Filesystem(), path, []byte(content), 0o644); err != nil {
		b.err = fmt.Errorf("write %s: %w", path, err)
		return b
	}
	if _, err := b.wt.Add(path); err != nil {
		b.err = fmt.Errorf("add %s: %w", path, err)
	}
	return b
}

// Symlink stages a symbolic link at path pointing at target, creating parent
// directories as needed. It does not commit; call Commit to persist.
func (b *Builder) Symlink(path, target string) *Builder {
	if !b.mkdirFor(path) {
		return b
	}
	if err := b.wt.Filesystem().Symlink(target, path); err != nil {
		b.err = fmt.Errorf("symlink %s: %w", path, err)
		return b
	}
	if _, err := b.wt.Add(path); err != nil {
		b.err = fmt.Errorf("add %s: %w", path, err)
	}
	return b
}

// Submodule stages a submodule at path pinned to commit, a commit hash in
// some other repository, or moves an existing one there. Only the gitlink
// entry is staged (no .gitmodules), which is all a tree listing sees. It does
// not commit; call Commit to persist.
func (b *Builder) Submodule(path, commit string) *Builder {
	if b.err != nil {
		return b
	}
	id, ok := plumbing.FromHex(commit)
	if !ok {
		b.err = fmt.Errorf("submodule %s: malformed commit %q", path, commit)
		return b
	}
	idx, err := b.gr.Storer.Index()
	if err != nil {
		b.err = fmt.Errorf("index: %w", err)
		return b
	}
	e, err := idx.Entry(path) // moving a submodule updates its entry
	if err != nil {
		if e, err = idx.Add(path); err != nil {
			b.err = fmt.Errorf("index add %s: %w", path, err)
			return b
		}
	}
	e.Mode = filemode.Submodule
	e.Hash = id
	if err := b.gr.Storer.SetIndex(idx); err != nil {
		b.err = fmt.Errorf("set index: %w", err)
	}
	return b
}

// Remove deletes a tracked file and stages the deletion.
func (b *Builder) Remove(path string) *Builder {
	if b.err != nil {
		return b
	}
	if _, err := b.wt.Remove(path); err != nil {
		b.err = fmt.Errorf("remove %s: %w", path, err)
	}
	return b
}

// Move renames a tracked file, staging the rename.
func (b *Builder) Move(from, to string) *Builder {
	if !b.mkdirFor(to) {
		return b
	}
	if _, err := b.wt.Move(from, to); err != nil {
		b.err = fmt.Errorf("move %s -> %s: %w", from, to, err)
	}
	return b
}

// Commit records the staged changes as a commit by DefaultAuthor. Use CommitBy
// to attribute to a specific author.
func (b *Builder) Commit(msg string) *Builder {
	return b.CommitBy(msg, DefaultAuthor)
}

// CommitBy records the staged changes as a commit by the given author.
func (b *Builder) CommitBy(msg string, author Author) *Builder {
	if b.err != nil {
		return b
	}
	return b.commit(msg, author, &gogit.CommitOptions{})
}

// CommitMerge records the staged changes as a merge commit of branch into the
// current branch: its parents are HEAD and branch's tip. It does not merge
// trees, so stage the merged content first.
func (b *Builder) CommitMerge(branch, msg string) *Builder {
	head := b.Head()
	if b.err != nil {
		return b
	}
	ref, err := b.gr.Reference(plumbing.NewBranchReferenceName(branch), true)
	if err != nil {
		b.err = fmt.Errorf("merge %s: %w", branch, err)
		return b
	}
	return b.commit(msg, DefaultAuthor, &gogit.CommitOptions{
		Parents: []plumbing.Hash{head, ref.Hash()},
		// A merge can keep HEAD's tree unchanged.
		AllowEmptyCommits: true,
	})
}

// commit records the staged changes with opts, by author at the Builder's
// clock, then advances the clock.
func (b *Builder) commit(msg string, author Author, opts *gogit.CommitOptions) *Builder {
	sig := signature(author, b.when)
	opts.Author, opts.Committer = sig, sig
	if _, err := b.wt.Commit(msg, opts); err != nil {
		b.err = fmt.Errorf("commit %q: %w", msg, err)
		return b
	}
	b.when = b.when.Add(time.Minute)
	return b
}

// mkdirFor creates the parent directories of p in the working tree, reporting
// whether the Builder can go on.
func (b *Builder) mkdirFor(p string) bool {
	if b.err != nil {
		return false
	}
	if dir := path.Dir(p); dir != "." {
		if err := b.wt.Filesystem().MkdirAll(dir, 0o755); err != nil {
			b.err = fmt.Errorf("mkdir %s: %w", dir, err)
			return false
		}
	}
	return true
}

// Head returns the hash HEAD currently points at. It returns the zero hash if
// building has already failed.
func (b *Builder) Head() plumbing.Hash {
	if b.err != nil {
		return plumbing.ZeroHash
	}
	ref, err := b.gr.Head()
	if err != nil {
		b.err = fmt.Errorf("head: %w", err)
		return plumbing.ZeroHash
	}
	return ref.Hash()
}

// DefaultBranch returns the short name of the branch HEAD currently points at.
// It is used instead of hard-coding "master"/"main" so fixtures track whatever
// go-git initialises the repository with. It returns "" if building has failed.
func (b *Builder) DefaultBranch() string {
	if b.err != nil {
		return ""
	}
	ref, err := b.gr.Head()
	if err != nil {
		b.err = fmt.Errorf("head: %w", err)
		return ""
	}
	if !ref.Name().IsBranch() {
		b.err = fmt.Errorf("HEAD is not on a branch: %s", ref.Name())
		return ""
	}
	return ref.Name().Short()
}

// Branch creates a new branch at the current HEAD and checks it out so that
// subsequent commits land on it.
func (b *Builder) Branch(name string) *Builder {
	if b.err != nil {
		return b
	}
	if err := b.wt.Checkout(&gogit.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName(name),
		Create: true,
	}); err != nil {
		b.err = fmt.Errorf("create branch %s: %w", name, err)
	}
	return b
}

// Checkout switches to an existing branch so later commits land on it.
func (b *Builder) Checkout(name string) *Builder {
	if b.err != nil {
		return b
	}
	if err := b.wt.Checkout(&gogit.CheckoutOptions{
		Branch: plumbing.NewBranchReferenceName(name),
	}); err != nil {
		b.err = fmt.Errorf("checkout %s: %w", name, err)
	}
	return b
}

// Tag creates a lightweight tag at the current HEAD.
func (b *Builder) Tag(name string) *Builder {
	head := b.Head()
	if b.err != nil {
		return b
	}
	if _, err := b.gr.CreateTag(name, head, nil); err != nil {
		b.err = fmt.Errorf("tag %s: %w", name, err)
	}
	return b
}

// AnnotatedTag creates an annotated tag at the current HEAD with a message.
func (b *Builder) AnnotatedTag(name, msg string) *Builder {
	head := b.Head()
	if b.err != nil {
		return b
	}
	if _, err := b.gr.CreateTag(name, head, &gogit.CreateTagOptions{
		Tagger:  signature(DefaultAuthor, b.when),
		Message: msg,
	}); err != nil {
		b.err = fmt.Errorf("annotated tag %s: %w", name, err)
	}
	return b
}

// initRepo initialises a non-bare repository at rel and returns it.
func initRepo(fs billy.Filesystem, rel string) (*gogit.Repository, error) {
	worktree, err := chroot(fs, rel)
	if err != nil {
		return nil, fmt.Errorf("chroot %s: %w", rel, err)
	}
	dotgit, err := worktree.Chroot(gogit.GitDirName)
	if err != nil {
		return nil, fmt.Errorf("chroot .git: %w", err)
	}

	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	gr, err := gogit.Init(storer, gogit.WithWorkTree(worktree))
	if err != nil {
		return nil, fmt.Errorf("init %s: %w", rel, err)
	}
	return gr, nil
}

// initBareRepoWorktree initialises a bare repository whose git storage lives
// directly at rel, paired with a throwaway in-memory working tree the Builder
// stages against. The commit machinery needs a working tree, but only the
// storage at rel is kept, so the on-disk result is a genuine bare layout
// (HEAD/objects/refs and a config saying it is bare at rel, no .git
// directory).
func initBareRepoWorktree(fs billy.Filesystem, rel string) (*gogit.Repository, error) {
	dotgit, err := chroot(fs, rel)
	if err != nil {
		return nil, fmt.Errorf("chroot %s: %w", rel, err)
	}

	storer := filesystem.NewStorage(dotgit, cache.NewObjectLRUDefault())
	gr, err := gogit.Init(storer, gogit.WithWorkTree(memfs.New()))
	if err != nil {
		return nil, fmt.Errorf("init bare %s: %w", rel, err)
	}
	// Init, given a working tree, writes no config: a bare repository has
	// one, saying it is bare, which is how it is told one when served.
	cfg, err := gr.Config()
	if err != nil {
		return nil, fmt.Errorf("config %s: %w", rel, err)
	}
	cfg.Core.IsBare = true
	if err := gr.SetConfig(cfg); err != nil {
		return nil, fmt.Errorf("config %s: %w", rel, err)
	}
	return gr, nil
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

// chroot mkdir-ps rel in fs and returns a filesystem rooted at it.
func chroot(fs billy.Filesystem, rel string) (billy.Filesystem, error) {
	if err := fs.MkdirAll(rel, 0o755); err != nil {
		return nil, err
	}
	return fs.Chroot(rel)
}
