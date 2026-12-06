// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package load

import (
	"errors"

	"github.com/onee-only/sshtash/internal/storage"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Storage is an open data directory, and its catalog.
type Storage struct {
	*storage.Storage
	Store *metadata.BoltStore
}

// Close closes the catalog, and the data directory.
func (s Storage) Close() error {
	var err error
	if s.Store != nil {
		err = s.Store.Close()
	}
	if s.Storage != nil {
		err = errors.Join(err, s.Storage.Close())
	}
	return err
}

// ErrNoData is Open given no data directory.
var ErrNoData = errors.New("storage: no data directory: set [storage] data in the configuration file, or --data")

// Open opens the data directory data, creating it if missing, and its
// catalog: the catalog in data/sshtash.db, the repositories in data/repos
// (see storage.Open). Without data, it is ErrNoData.
func Open(data string) (Storage, error) {
	if data == "" {
		return Storage{}, ErrNoData
	}
	st, err := storage.Open(data)
	if err != nil {
		return Storage{}, err
	}
	store, err := metadata.Open(st)
	if err != nil {
		_ = st.Close()
		return Storage{}, err
	}
	return Storage{
		Storage: st,
		Store:   store,
	}, nil
}
