// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package storage is sshtash's data directory: the repositories, under
// repos/, and for what else keeps data, a bbolt database or a directory
// of its own, each by name. Its subpackages keep their data in it:
// metadata the catalog, in sshtash.db, and kv the plugins' stores, in
// plugins.db.
package storage

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/osfs"
	bolt "go.etcd.io/bbolt"
)

// Storage is a data directory, open. Its methods may be called from any
// goroutine.
type Storage struct {
	dir   string
	temp  bool // removed by Close
	repos billy.Filesystem
}

// Open opens the data directory dir, making it, and its repos/, if missing.
func Open(dir string) (*Storage, error) {
	if dir == "" {
		return nil, errors.New("storage: no data directory")
	}
	return open(dir, false)
}

// Temp is a data directory of its own, made for the while, and removed by
// Close: for what keeps no data.
func Temp() (*Storage, error) {
	dir, err := os.MkdirTemp("", "sshtash-")
	if err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	return open(dir, true)
}

func open(dir string, temp bool) (*Storage, error) {
	root := filepath.Join(dir, "repos")
	if err := os.MkdirAll(root, 0o750); err != nil {
		return nil, fmt.Errorf("storage: %w", err)
	}
	return &Storage{
		dir:  dir,
		temp: temp,
		// Bound to root: no path in the catalog reaches outside it.
		repos: osfs.New(root, osfs.WithBoundOS()),
	}, nil
}

// Path is the data directory.
func (s *Storage) Path() string { return s.dir }

// Repos is the filesystem the repositories are in, repos/: the catalog's
// paths are relative to it.
func (s *Storage) Repos() billy.Filesystem { return s.repos }

// dbTimeout is how long DB waits for a database another process has open.
const dbTimeout = time.Second

// DB opens the database name, name.db, making it if missing: a new handle,
// which the caller closes. A database another process has open (another
// sshtash on the directory) is an error, after a second's wait.
func (s *Storage) DB(name string) (*bolt.DB, error) {
	db, err := bolt.Open(filepath.Join(s.dir, name+".db"), 0o600, &bolt.Options{Timeout: dbTimeout})
	if err != nil {
		return nil, fmt.Errorf("storage: the database %s: %w", name, err)
	}
	return db, nil
}

// Dir is the directory name (a slash-separated path), made if missing.
func (s *Storage) Dir(name string) (string, error) {
	dir := filepath.Join(s.dir, filepath.FromSlash(name))
	if err := os.MkdirAll(dir, 0o750); err != nil {
		return "", fmt.Errorf("storage: %w", err)
	}
	return dir, nil
}

// Close removes a Temp directory; the databases DB opened are their
// callers' to close first.
func (s *Storage) Close() error {
	if !s.temp {
		return nil
	}
	if err := os.RemoveAll(s.dir); err != nil {
		return fmt.Errorf("storage: %w", err)
	}
	return nil
}
