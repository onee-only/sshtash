// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package storage opens what the subcommands serve: the catalog and the
// filesystem its repositories are stored in, on disk under a data
// directory, or else the in-memory stub.
package storage

import (
	"fmt"
	"os"
	"path/filepath"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"
	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/stub"
)

// Storage is an open catalog and the filesystem its paths are relative to.
type Storage struct {
	FS    billy.Filesystem
	Store metadata.Store
	// DB is the database the catalog is in, nil for the stub's: the
	// plugins keep their data in it too.
	DB    *bolt.DB
	close func() error
}

// Close closes the catalog.
func (s Storage) Close() error {
	if s.close == nil {
		return nil
	}
	return s.close()
}

// FlagUsage describes the --data flag.
const FlagUsage = "directory to keep the catalog (sshtash.db) and the repositories (repos/) in; " +
	"without it, fixture repositories are served from memory and every change is lost on exit"

// Open opens the catalog and the repositories under the directory data,
// creating them if missing: the catalog in data/sshtash.db, the repositories
// in data/repos. With data "", it builds the in-memory stub instead.
func Open(data string) (Storage, error) {
	if data == "" {
		fs, store, err := stub.Build()
		if err != nil {
			return Storage{}, err
		}
		return Storage{FS: fs, Store: store}, nil
	}
	root := filepath.Join(data, "repos")
	if err := os.MkdirAll(root, 0o750); err != nil {
		return Storage{}, fmt.Errorf("storage: %w", err)
	}
	store, err := metadata.OpenBolt(filepath.Join(data, "sshtash.db"))
	if err != nil {
		return Storage{}, err
	}
	// Bound to root: no path in the catalog reaches outside it.
	return Storage{FS: osfs.New(root, osfs.WithBoundOS()), Store: store, DB: store.DB(), close: store.Close}, nil
}
