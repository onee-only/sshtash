// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"strconv"
	"testing"

	bolt "go.etcd.io/bbolt"
)

// manyRepos is a store of n repositories, named repo-0 to repo-(n-1).
func manyRepos(b *testing.B, n int) *BoltStore {
	store := openTestStore(b)
	err := store.db.Update(func(tx *bolt.Tx) error {
		for i := range n {
			name := "repo-" + strconv.Itoa(i)
			if err := put(tx, Repo{Name: name, Path: name + ".git"}); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return store
}

// BenchmarkGetFolded finds one of 10,000 repositories by its name in
// another case, as an address typed so is.
func BenchmarkGetFolded(b *testing.B) {
	store := manyRepos(b, 10_000)
	for b.Loop() {
		if _, err := store.Get(b.Context(), "REPO-5000"); err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkCreate makes a repository beside 10,000, its name checked as
// free in every case.
func BenchmarkCreate(b *testing.B) {
	store := manyRepos(b, 10_000)
	i := 0
	for b.Loop() {
		i++
		name := "new-" + strconv.Itoa(i)
		mustCreate(b, store, Repo{Name: name, Path: name + ".git"})
	}
}
