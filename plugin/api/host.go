// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package api is sshtash to a plugin: the Host it is given at Start, the
// catalog and the repositories it reads through it, and the types they
// share with sshtash, with what its configuration holds (Path, Duration,
// Size). It has nothing of the screen: a plugin's daemon, apart from
// sshtash, may import it for those.
package api

import (
	"context"

	"charm.land/log/v2"
)

// Host is sshtash, to a plugin: one for each plugin, given it at Start.
type Host interface {
	// Mode is how sshtash runs.
	Mode() Mode
	// Repos is the catalog of repositories, to read.
	Repos() Repos
	// Open opens the repository id, to read: the handle every session
	// shares, so what is pushed shows at once.
	Open(ctx context.Context, id RepoID) (Reader, error)
	// KV is the plugin's own store, kept with the other plugins', apart
	// from the catalog.
	KV() KV
	// Dir is the plugin's own directory, for what is too large for its KV
	// (logs, say): <data>/plugins/<name>, or a temporary one, gone when
	// sshtash stops, when it keeps no data.
	Dir() string
	// Go runs fn in a goroutine of its own, until it returns or ctx, done
	// when sshtash stops, is. sshtash waits for it as it stops. A panic in
	// fn is recovered from, and fn's error logged, under name.
	Go(name string, fn func(ctx context.Context) error)
	// Logger logs as the plugin.
	Logger() *log.Logger
	// Relabel says the plugin's labels changed (see plugin.Hooks.Labels):
	// the index, and the repositories' screens, ask for them again. It
	// does not wait.
	Relabel()

	// ParseRemoteURL checks raw is a Remote's URL, with no credentials in
	// it, and says where it points: ErrRemoteURL if it is not.
	ParseRemoteURL(raw string) (Endpoint, error)
	// LsRemote lists the refs rem has.
	LsRemote(ctx context.Context, rem Remote) ([]RemoteRef, error)
	// Push brings rem's branches and tags to the repository id's, and
	// returns the refs it was to change: one the remote refused has an
	// Err. It reads the handle every session shares.
	Push(ctx context.Context, id RepoID, rem Remote, opts SyncOptions) ([]RefResult, error)
	// Fetch brings the repository id's branches and tags to rem's, and
	// returns the refs that changed. It has the repository to itself
	// while it does (no push to it meanwhile); the repository's LastUpdate
	// is then now, and every plugin is told it changed.
	Fetch(ctx context.Context, id RepoID, rem Remote, opts SyncOptions) ([]RefResult, error)
}

// Repos is the catalog, to read. Private repositories are listed too: what
// a plugin shows of them, it shows to the admin alone (see Viewer).
type Repos interface {
	// List is every repository, by name.
	List(ctx context.Context) ([]Repo, error)
	// ByID is the repository id, or ErrNotFound.
	ByID(ctx context.Context, id RepoID) (Repo, error)
	// ByName is the repository named name, or ErrNotFound.
	ByName(ctx context.Context, name string) (Repo, error)
}

// Reader reads a repository. A revision (rev) is a branch, a tag, a commit
// hash, or what else git resolves.
type Reader interface {
	// HeadRef is the ref HEAD names, or ErrNoHead.
	HeadRef(ctx context.Context) (Ref, error)
	// Branches are the branches, by name.
	Branches(ctx context.Context) ([]Ref, error)
	// Tags are the tags, by name.
	Tags(ctx context.Context) ([]Ref, error)
	// Commit is the commit rev names, or ErrResolve.
	Commit(ctx context.Context, rev string) (*Commit, error)
	// ResolveCommit is the commit a hash prefix names.
	ResolveCommit(ctx context.Context, prefix string) (*Commit, error)
	// Log walks the history from rev, newest first.
	Log(ctx context.Context, rev string) (LogIter, error)
	// Tree lists the directory dir ("" for the root) at rev.
	Tree(ctx context.Context, rev, dir string) ([]TreeEntry, error)
	// Blob is the file hash, or ErrTooLarge if it is over maxSize bytes.
	Blob(ctx context.Context, hash string, maxSize int64) ([]byte, error)
	// Refs is every ref under refs/, by name, each the hash it names as it
	// is: an annotated tag's own, not its commit's.
	Refs(ctx context.Context) (map[string]string, error)
}

// KV is a plugin's store: a bucket of its own, in transactions. A
// transaction's fn sees the store as it is, alone; Update's changes are kept
// if fn returns nil, and none of them otherwise.
type KV interface {
	View(fn func(b Bucket) error) error
	Update(fn func(b Bucket) error) error
}

// Bucket is keys and their values, in order of their bytes, and buckets
// within. What it returns is good until its transaction ends: a value kept
// longer is copied.
type Bucket interface {
	// Get is key's value, nil if there is none.
	Get(key []byte) []byte
	// Put sets key's value. Only in Update.
	Put(key, value []byte) error
	// Delete removes key, if it is there. Only in Update.
	Delete(key []byte) error
	// ForEach calls fn for each key starting with prefix, in order, until
	// fn returns an error, which ForEach returns.
	ForEach(prefix []byte, fn func(key, value []byte) error) error
	// Bucket is the bucket within named name, made if there is none and
	// this is Update; in View, a missing one is an empty bucket.
	Bucket(name []byte) (Bucket, error)
}

// Mode is how sshtash runs.
type Mode int

const (
	// Serve is "sshtash serve": the SSH server.
	Serve Mode = iota
	// Local is "sshtash local": the TUI in the local terminal. Nothing is
	// pushed.
	Local
)

func (m Mode) String() string {
	if m == Local {
		return "local"
	}
	return "serve"
}

// Viewer is who is looking at a screen.
type Viewer struct {
	// Admin is whether it is the admin: anyone else may see public
	// repositories only, and nothing of the private ones.
	Admin bool
}
