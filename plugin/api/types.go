// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package api

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	gossh "golang.org/x/crypto/ssh"
)

// The types sshtash shares with plugins. sshtash uses them itself, under
// these names, so they are the API's: none of sshtash's internals is in it.

// RepoID identifies a repository for as long as it exists: its Repo.Path,
// which a rename does not change. It is what a plugin keys what it keeps of
// a repository by.
type RepoID = string

// Repo is a repository as catalogued. Its Path is its RepoID.
type Repo struct {
	// Name is the repository's unique, human-facing identifier (e.g.
	// "my-project"). It is the key the catalog finds it by, in any case
	// (see FoldName).
	Name string
	// Path is the location at which the repository can be opened, relative to
	// the filesystem that holds repositories.
	Path string
	// Description is a short human description managed outside of git.
	Description string
	// Created is when the repository was added to the catalog, if tracked.
	// Zero when unknown.
	Created time.Time
	// LastUpdate is the repository's most recent activity, if tracked. Zero
	// when unknown.
	LastUpdate time.Time
	// Private repositories are the admin's alone: to anyone else, they do
	// not exist.
	Private bool `json:",omitempty"`
}

// FoldName is the key of a repository's name in any case, as sshtash finds
// a repository by its name: names that differ in case alone share it.
func FoldName(name string) string { return strings.ToLower(name) }

// Changes is what of a repository changed (see plugin.Hooks.Changed):
// ChangedRefs, ChangedCatalog, or both.
type Changes uint8

const (
	// ChangedRefs: its branches or tags, as a push or a fetch changes
	// them.
	ChangedRefs Changes = 1 << iota
	// ChangedCatalog: what the catalog has of it: it was made, renamed,
	// described, made private or public, or deleted.
	ChangedCatalog
	// ChangedAny: either, as may be: what changed while the plugin was not
	// running.
	ChangedAny = ChangedRefs | ChangedCatalog
)

// Has reports whether c has any of what.
func (c Changes) Has(what Changes) bool { return c&what != 0 }

// RefKind distinguishes a branch from a tag in a Ref.
type RefKind int

const (
	// RefBranch is a branch reference (refs/heads/*).
	RefBranch RefKind = iota
	// RefTag is a tag reference (refs/tags/*), lightweight or annotated.
	RefTag
	// RefCommit is a single commit picked by hash rather than through a
	// branch or tag. Branches and Tags never return it.
	RefCommit
)

// Ref is a named reference the UI can offer for selection: a branch or a tag,
// together with the commit it ultimately points at. For annotated tags Hash is
// the target commit, not the tag object, so callers always get a commit.
type Ref struct {
	// Name is the short reference name for display, e.g. "main",
	// "feature/x", "v0.1.0". It is ambiguous on its own (a branch and a tag
	// may share it); use Full to identify or resolve the ref.
	Name string
	// Full is the unambiguous reference name, e.g. "refs/heads/main" or
	// "refs/tags/v0.1.0", or the full commit hash for a RefCommit. It is
	// what should be passed to Commit to resolve the ref.
	Full string
	// Kind is whether this is a branch, a tag or a single commit.
	Kind RefKind
	// Hash is the hash of the commit the ref resolved to when listed.
	Hash string
}

// Commit is a commit, as read.
type Commit struct {
	// Hash is the commit's object hash.
	Hash string
	// Subject is the first line of the commit message.
	Subject string
	// Body is the commit message after the subject, with the blank line that
	// separates them removed. It is empty for single-line messages.
	Body string
	// Committer is who recorded the commit and when; its When is the
	// commit's timestamp as shown in listings.
	Committer Signature
}

// Signature is who made a commit and when.
type Signature struct {
	Name  string
	Email string
	When  time.Time
}

// EntryKind distinguishes a file from a directory in a tree listing.
type EntryKind int

const (
	// EntryFile is a regular (possibly executable) file.
	EntryFile EntryKind = iota
	// EntryDir is a subdirectory.
	EntryDir
	// EntrySymlink is a symbolic link. Its blob holds the link target.
	EntrySymlink
	// EntrySubmodule is a submodule. Its Hash is a commit in another
	// repository, which this one cannot read.
	EntrySubmodule
)

// TreeEntry is a single entry in a directory listing at a revision.
type TreeEntry struct {
	// Name is the entry's base name within its directory.
	Name string
	// Path is the entry's full slash-separated path from the repository root.
	Path string
	// Kind is whether the entry is a file or a directory.
	Kind EntryKind
	// Hash is the entry's object hash: for a file or symlink, the blob to
	// pass to Blob. Submodule entries name a commit in another repository,
	// which Blob cannot read.
	Hash string
}

// LogIter walks a commit's history, newest first (see Reader.Log). Every
// read takes the context of its own caller, since a walk outlives the
// request that started it. It is not safe for concurrent use.
type LogIter interface {
	// Next returns up to n more commits. Fewer than n, with a nil error,
	// means the history ended. After an error, the walk cannot be resumed.
	Next(ctx context.Context, n int) ([]Commit, error)
	// Skip moves past up to n commits without returning them, and reports
	// how many it skipped. Errors are as for Next.
	Skip(ctx context.Context, n int) (int, error)
	// Close lets go of the walk.
	Close()
}

// RefUpdate is a ref a push changes (see plugin.Hooks.PreReceive): Name
// from Old to New, full hashes. Old is "" for a ref the push creates, New
// "" for one it deletes.
type RefUpdate struct {
	Name, Old, New string
}

// Remote is a repository elsewhere, to push to or fetch from (see
// Host.Push, Host.Fetch and Host.LsRemote): over https, http or ssh, and
// nothing else. Nothing of the user running sshtash is read for it: no
// ~/.ssh/config, no known_hosts but the one its Auth names, no agent, no
// git credentials.
type Remote struct {
	// URL is the remote's, as git takes it: https://host/path,
	// ssh://user@host/path or user@host:path. It carries no credentials:
	// those are Auth.
	URL string
	// Auth is how sshtash proves itself to the remote: nil for not at all,
	// which ssh does not allow.
	Auth Auth
	// CABundle is PEM certificates trusted for https besides the system's.
	CABundle []byte
}

// Auth is a Remote's credentials: HTTPBasic or SSHKey.
type Auth interface{ isAuth() }

// BasicAuth is HTTPBasic's.
type BasicAuth struct{ User, Password string }

func (BasicAuth) isAuth() {}

// HTTPBasic is a user and password (a token, most often) for https. It is
// sent to the remote's origin alone: a redirect elsewhere goes without it.
// It is never sent over plain http.
func HTTPBasic(user, password string) Auth { return BasicAuth{user, password} }

// KeyAuth is SSHKey's.
type KeyAuth struct {
	Signer     gossh.Signer
	KnownHosts string
}

func (KeyAuth) isAuth() {}

// SSHKey is a private key, in PEM without a passphrase, for ssh; the
// remote's host key is checked against the known_hosts file knownHosts,
// which may not exist yet (no host is known then).
func SSHKey(pem []byte, knownHosts string) (Auth, error) {
	signer, err := gossh.ParsePrivateKey(pem)
	if err != nil {
		return nil, fmt.Errorf("git: the ssh key: %w", err)
	}
	if knownHosts == "" {
		return nil, errors.New("git: an ssh key needs a known_hosts file")
	}
	return KeyAuth{Signer: signer, KnownHosts: knownHosts}, nil
}

// Endpoint is where a remote URL points (see Host.ParseRemoteURL).
type Endpoint struct {
	Scheme string // https, http or ssh
	Host   string // the host name, without a port
}

// RemoteRef is a ref a remote has: Hash, or Target for a symbolic one
// (HEAD, most often).
type RemoteRef struct {
	Name, Hash, Target string
}

// SyncOptions is how Host.Push and Host.Fetch bring the branches and tags
// of one repository to the other.
type SyncOptions struct {
	// Force changes a ref that has moved elsewhere than ahead: a branch
	// rewritten, a tag moved. Without it, such a ref is left, and said so.
	Force bool
	// Prune deletes the refs the other repository does not have.
	Prune bool
	// MaxSize is how much Fetch may read from the remote, 0 for no limit:
	// over it, nothing is fetched (ErrTooLarge).
	MaxSize int64
	// FollowHead has Fetch point HEAD where the remote's does.
	FollowHead bool
}

// RefResult is what became of a ref Push or Fetch was to change: Old is
// where it was, New where it is now ("" for absent). Err says why it is not
// where it was to be, "" if it is.
type RefResult struct {
	Name, Old, New string
	Err            string
}

// UnknownHostError is an ssh remote whose host key known_hosts does not
// have. Line is the known_hosts line that trusts it.
type UnknownHostError struct {
	Host        string // as known_hosts names it
	Fingerprint string // SHA256:...
	Line        string
}

func (e *UnknownHostError) Error() string {
	return fmt.Sprintf("git: %s is an unknown host (key %s)", e.Host, e.Fingerprint)
}

// HostKeyChangedError is an ssh remote whose host key is not the one
// known_hosts has for it: another host, or one whose key was changed.
type HostKeyChangedError struct {
	Host        string
	Fingerprint string // the key offered
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("git: %s offered the key %s, not the one known_hosts has for it", e.Host, e.Fingerprint)
}

// The errors sshtash's calls return, to tell with errors.Is.
var (
	// ErrNotFound: no such repository.
	ErrNotFound = errors.New("metadata: repository not found")
	// ErrResolve: a revision that names no commit (an unknown
	// branch/tag/hash, or a ref that does not peel to a commit).
	ErrResolve = errors.New("git: cannot resolve revision")
	// ErrNoHead: a repository whose HEAD leads to no commit (an empty one).
	ErrNoHead = errors.New("git: HEAD does not point at a commit")
	// ErrPathNotFound: no such path at the revision.
	ErrPathNotFound = errors.New("git: path not found")
	// ErrNotBlob: a hash that is no file's (it is malformed, missing, or
	// another kind of object).
	ErrNotBlob = errors.New("git: not a blob")
	// ErrTooLarge: a file over the size asked for, or a fetch over
	// SyncOptions.MaxSize.
	ErrTooLarge = errors.New("git: file too large")
	// ErrRemoteURL: a URL that is no Remote's.
	ErrRemoteURL = errors.New("git: not a remote URL")
	// ErrRemoteEmpty: a fetch from a remote with no refs, which is not
	// made, so a mirror of it is not emptied.
	ErrRemoteEmpty = errors.New("git: the remote repository is empty")
	// ErrLocalEmpty: a push of a repository with no branches or tags,
	// which is not made, so the remote is not emptied.
	ErrLocalEmpty = errors.New("git: the repository has no branches or tags to push")
)
