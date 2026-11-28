// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"sync/atomic"
	"testing"

	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6/plumbing"
)

// TestRefsReadWhileWritten checks a ref read while it is written through
// the same handle is the old or the new one, never a torn one: on disk,
// where go-git writes ref files in place.
func TestRefsReadWhileWritten(t *testing.T) {
	fs := osfs.New(t.TempDir(), osfs.WithBoundOS())
	if err := Init(fs, "r.git"); err != nil {
		t.Fatal(err)
	}
	r, err := Open(fs, "r.git")
	if err != nil {
		t.Fatal(err)
	}
	name := plumbing.NewBranchReferenceName("main")
	hashes := []plumbing.Hash{
		plumbing.NewHash("1111111111111111111111111111111111111111"),
		plumbing.NewHash("2222222222222222222222222222222222222222"),
	}
	if err := r.repo.Storer.SetReference(plumbing.NewHashReference(name, hashes[0])); err != nil {
		t.Fatal(err)
	}
	var stop atomic.Bool
	torn := make(chan int)
	go func() {
		n := 0
		for !stop.Load() {
			ref, err := r.repo.Storer.Reference(name)
			if err != nil || (ref.Hash() != hashes[0] && ref.Hash() != hashes[1]) {
				n++
			}
			if iter, err := r.repo.References(); err != nil {
				n++
			} else {
				_ = iter.ForEach(func(*plumbing.Reference) error { return nil })
			}
		}
		torn <- n
	}()
	for i := range 5000 {
		if err := r.repo.Storer.SetReference(plumbing.NewHashReference(name, hashes[i%2])); err != nil {
			t.Fatal(err)
		}
	}
	stop.Store(true)
	if n := <-torn; n != 0 {
		t.Errorf("%d reads found the ref torn", n)
	}
}
