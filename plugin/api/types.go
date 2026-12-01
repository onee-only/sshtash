// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package api

import (
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
)

// The types sshtash shares with plugins: its own, under these names, so a
// plugin uses them without importing sshtash's internals.
type (
	// Repo is a repository as catalogued. Its Path is its RepoID.
	Repo = metadata.Repo
	// Changes is what of a repository changed (see plugin.Hooks.Changed):
	// ChangedRefs, ChangedCatalog, or both.
	Changes = repos.Changes
	// RepoID identifies a repository for as long as it exists: its
	// Repo.Path, which a rename does not change. It is what a plugin keys
	// what it keeps of a repository by.
	RepoID = string

	// Ref is a branch or a tag, and the commit it points at.
	Ref = git.Ref
	// RefKind is what a Ref is.
	RefKind = git.RefKind
	// Commit is a commit, as read.
	Commit = git.Commit
	// Signature is a commit's author or committer.
	Signature = git.Signature
	// TreeEntry is an entry of a directory, as listed.
	TreeEntry = git.TreeEntry
	// EntryKind is what a TreeEntry is.
	EntryKind = git.EntryKind
	// LogIter walks a commit's history (see Reader.Log).
	LogIter = git.LogIter
	// RefUpdate is a ref a push changes (see plugin.Hooks.PreReceive).
	RefUpdate = git.RefUpdate

	// Remote is a repository elsewhere, over https, http or ssh (see
	// Host.Push, Host.Fetch).
	Remote = git.Remote
	// Auth is a Remote's credentials: HTTPBasic or SSHKey.
	Auth = git.Auth
	// Endpoint is where a remote URL points (see ParseRemoteURL).
	Endpoint = git.Endpoint
	// RemoteRef is a ref a Remote has.
	RemoteRef = git.RemoteRef
	// SyncOptions is how Host.Push and Host.Fetch sync branches and tags.
	SyncOptions = git.SyncOptions
	// RefResult is what became of a ref a sync was to change.
	RefResult = git.RefResult
	// UnknownHostError is an ssh host known_hosts does not have: its Line
	// trusts it.
	UnknownHostError = git.UnknownHostError
	// HostKeyChangedError is an ssh host offering another key than the
	// one known_hosts has.
	HostKeyChangedError = git.HostKeyChangedError
)

// HTTPBasic is a user and password (a token) for https, sent to the
// remote's origin alone, and never over plain http.
func HTTPBasic(user, password string) Auth { return git.HTTPBasic(user, password) }

// SSHKey is a private key in PEM, without a passphrase, checking hosts
// against the known_hosts file knownHosts (which may not exist yet).
func SSHKey(pem []byte, knownHosts string) (Auth, error) { return git.SSHKey(pem, knownHosts) }

// ParseRemoteURL checks raw is a Remote's URL, with no credentials in it,
// and says where it points.
func ParseRemoteURL(raw string) (Endpoint, error) { return git.ParseRemoteURL(raw) }

// FoldName is the key of a repository's name in any case, as sshtash finds
// a repository by its name: names that differ in case alone share it.
func FoldName(name string) string { return metadata.FoldName(name) }

// What of a repository changed (see plugin.Hooks.Changed).
const (
	// ChangedRefs: its branches or tags, as a push or a fetch changes
	// them.
	ChangedRefs = repos.ChangedRefs
	// ChangedCatalog: what the catalog has of it: it was made, renamed,
	// described, made private or public, or deleted.
	ChangedCatalog = repos.ChangedCatalog
	// ChangedAny: either, as may be: what changed while the plugin was not
	// running.
	ChangedAny = repos.ChangedAny
)

// The kinds of Ref and of TreeEntry.
const (
	RefBranch = git.RefBranch
	RefTag    = git.RefTag
	RefCommit = git.RefCommit

	EntryFile      = git.EntryFile
	EntryDir       = git.EntryDir
	EntrySymlink   = git.EntrySymlink
	EntrySubmodule = git.EntrySubmodule
)

// The errors sshtash's calls return, to tell with errors.Is.
var (
	// ErrNotFound: no such repository.
	ErrNotFound = metadata.ErrNotFound
	// ErrResolve: a revision that names no commit.
	ErrResolve = git.ErrResolve
	// ErrNoHead: a repository whose HEAD leads to no commit (an empty one).
	ErrNoHead = git.ErrNoHead
	// ErrPathNotFound: no such path at the revision.
	ErrPathNotFound = git.ErrPathNotFound
	// ErrNotBlob: a hash that is no file's.
	ErrNotBlob = git.ErrNotBlob
	// ErrTooLarge: a file over the size asked for, or a fetch over
	// SyncOptions.MaxSize.
	ErrTooLarge = git.ErrTooLarge
	// ErrRemoteURL: a URL that is no Remote's.
	ErrRemoteURL = git.ErrRemoteURL
	// ErrRemoteEmpty: a fetch from a remote with no refs, which is not
	// made, so a mirror of it is not emptied.
	ErrRemoteEmpty = git.ErrRemoteEmpty
	// ErrLocalEmpty: a push of a repository with no branches or tags,
	// which is not made, so the remote is not emptied.
	ErrLocalEmpty = git.ErrLocalEmpty
)
