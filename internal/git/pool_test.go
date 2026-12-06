// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"
	"testing/synctest"
	"time"

	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-billy/v6/osfs"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/format/packfile"
	"github.com/go-git/go-git/v6/plumbing/storer"
	"github.com/go-git/go-git/v6/storage"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestPoolShares checks a repository is opened once, however its path is
// written, and opened again once forgotten.
func TestPoolShares(t *testing.T) {
	fs := memfs.New()
	for _, name := range []string{"a.git", "b.git"} {
		if err := Init(fs, name); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPool(fs, Limits{})
	a, err := p.Open("a.git")
	if err != nil {
		t.Fatal(err)
	}
	for _, rel := range []string{"a.git", "/a.git", "./a.git/", "b.git/../a.git"} {
		if again, err := p.Open(rel); err != nil || again != a {
			t.Errorf("Open(%q) = %p, %v; want the handle open, %p", rel, again, err, a)
		}
	}
	if b, err := p.Open("b.git"); err != nil || b == a {
		t.Errorf("b.git: %p, %v; want a handle of its own", b, err)
	}
	p.Forget("/a.git")
	if again, err := p.Open("a.git"); err != nil || again == a {
		t.Errorf("forgotten, Open = %p, %v; want a new handle", again, err)
	}
	if p.FS() != fs {
		t.Error("FS is not the pool's filesystem")
	}
}

// TestPoolKeepsRecent checks the pool lets go of the repositories least
// recently opened past its size, and does not keep one that fails to open.
func TestPoolKeepsRecent(t *testing.T) {
	fs := memfs.New()
	for i := range 3 {
		if err := Init(fs, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPool(fs, Limits{OpenRepositories: 2})
	first := map[string]*Repository{}
	for _, rel := range []string{"0", "1", "0", "2"} { // 1 is the least recent
		r, err := p.Open(rel)
		if err != nil {
			t.Fatal(err)
		}
		if first[rel] == nil {
			first[rel] = r
		}
	}
	// In this order: opening 1 again lets go of another.
	for _, c := range []struct {
		rel  string
		kept bool
	}{{"0", true}, {"2", true}, {"1", false}} {
		r, err := p.Open(c.rel)
		if err != nil {
			t.Fatal(err)
		}
		if (r == first[c.rel]) != c.kept {
			t.Errorf("%s kept: %v, want %v", c.rel, !c.kept, c.kept)
		}
	}
	if _, err := p.Open("missing"); !errors.Is(err, ErrOpen) {
		t.Errorf("Open(missing) = %v, want ErrOpen", err)
	}
	if err := Init(fs, "missing"); err != nil {
		t.Fatal(err)
	}
	if _, err := p.Open("missing"); err != nil {
		t.Errorf("made since, Open(missing) = %v", err)
	}
}

// TestPoolLock checks changes to one repository wait for each other, not
// for another's, and that waiting gives up with its context.
func TestPoolLock(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		p := NewPool(memfs.New(), Limits{})
		unlock, err := p.Lock(t.Context(), "a.git")
		if err != nil {
			t.Fatal(err)
		}
		other, err := p.Lock(t.Context(), "b.git")
		if err != nil {
			t.Fatalf("b.git waited for a.git: %v", err)
		}
		other()

		ctx, cancel := context.WithTimeout(t.Context(), 20*time.Millisecond)
		defer cancel()
		if _, err := p.Lock(ctx, "/a.git"); !errors.Is(err, context.DeadlineExceeded) {
			t.Fatalf("Lock while locked = %v, want it to wait until ctx is done", err)
		}

		got := make(chan error, 1)
		go func() {
			again, err := p.Lock(t.Context(), "a.git")
			if err == nil {
				again()
			}
			got <- err
		}()
		synctest.Wait()
		select {
		case err := <-got:
			t.Fatalf("Lock did not wait: %v", err)
		default:
		}
		unlock()
		if err := <-got; err != nil {
			t.Errorf("Lock once unlocked = %v", err)
		}
	})
}

// TestPoolSeesPushes checks what is received through a pooled handle is
// read through it at once: the new commit, and the ref to it.
func TestPoolSeesPushes(t *testing.T) {
	fs := memfs.New()
	if err := Init(fs, "dst.git"); err != nil {
		t.Fatal(err)
	}
	p := NewPool(fs, Limits{})
	dst, err := p.Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	// Read once before: the handle knows the packs there are then.
	if _, err := dst.Blob(t.Context(), plumbing.ZeroHash.String(), 0); !errors.Is(err, ErrNotBlob) {
		t.Fatal(err)
	}

	src, b := build(t, git_util.Tagged)
	pushAll(t, src, dst)

	again, err := p.Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	head := b.Head().String()
	if c, err := again.Commit(t.Context(), head); err != nil || c.Hash != head {
		t.Errorf("Commit(%s) = %+v, %v", head, c, err)
	}
	tags, err := again.Tags(t.Context())
	if err != nil || len(tags) != 2 {
		t.Errorf("Tags = %v, %v; want the two pushed", tags, err)
	}
}

// pushAll writes every object of src into dst as one pack, through dst's
// storage, and points dst's refs where src's are: what receiving a push
// does.
func pushAll(t *testing.T, src, dst *Repository) {
	t.Helper()
	pushInto(t, src, dst.repo.Storer)
}

// pushInto is pushAll into the storage dst.
func pushInto(t *testing.T, src *Repository, dst storage.Storer) {
	t.Helper()
	objects, err := src.repo.Storer.IterEncodedObjects(plumbing.AnyObject)
	if err != nil {
		t.Fatal(err)
	}
	var hashes []plumbing.Hash
	if err := objects.ForEach(func(o plumbing.EncodedObject) error {
		hashes = append(hashes, o.Hash())
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	w, err := dst.(storer.PackfileWriter).PackfileWriter()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := packfile.NewEncoder(w, src.repo.Storer, false).Encode(hashes, 10); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	refs, err := src.repo.References()
	if err != nil {
		t.Fatal(err)
	}
	if err := refs.ForEach(func(r *plumbing.Reference) error {
		if r.Name() != plumbing.HEAD {
			return dst.SetReference(r)
		}
		return nil
	}); err != nil {
		t.Fatal(err)
	}
}

// TestPushLeavesReadsAlone checks a push starting to write its pack does
// not close the packs the repository's readers are reading, as writing it
// through the repository's own storage would.
func TestPushLeavesReadsAlone(t *testing.T) {
	src := memfs.New()
	big := strings.Repeat("0123456789abcdef", (largeObjectSize/16)*2) // read as it is used
	b := git_util.NewBareRepo(src, "src").Write("big", big).Commit("big")
	if err := b.Err(); err != nil {
		t.Fatal(err)
	}
	from, err := Open(src, "src")
	if err != nil {
		t.Fatal(err)
	}
	fs := osfs.New(t.TempDir(), osfs.WithBoundOS())
	if err := Init(fs, "dst.git"); err != nil {
		t.Fatal(err)
	}
	r, err := NewPool(fs, Limits{}).Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	pushAll(t, from, r) // in a pack: what is read below is read from it

	c, err := r.repo.CommitObject(b.Head())
	if err != nil {
		t.Fatal(err)
	}
	f, err := c.File("big")
	if err != nil {
		t.Fatal(err)
	}
	reader, err := f.Reader()
	if err != nil {
		t.Fatal(err)
	}
	defer reader.Close()
	head := make([]byte, 16)
	if _, err := io.ReadFull(reader, head); err != nil {
		t.Fatal(err)
	}

	push := r.pushStorage()
	defer func() { _ = push.Close() }()
	w, err := push.PackfileWriter()
	if err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}

	rest, err := io.ReadAll(reader)
	if err != nil {
		t.Fatalf("reading on once a push began: %v", err)
	}
	if string(head)+string(rest) != big {
		t.Error("read the wrong content")
	}
}

// TestPushShownWithItsRefs checks what a push writes is found through the
// repository's handle once the push's refs are: never a ref to an object
// the handle cannot find.
func TestPushShownWithItsRefs(t *testing.T) {
	from, b := build(t, git_util.Tagged)
	fs := osfs.New(t.TempDir(), osfs.WithBoundOS())
	if err := Init(fs, "dst.git"); err != nil {
		t.Fatal(err)
	}
	r, err := NewPool(fs, Limits{}).Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	// Read once before: the handle knows the packs there are then.
	if _, err := r.Blob(t.Context(), plumbing.ZeroHash.String(), 0); !errors.Is(err, ErrNotBlob) {
		t.Fatal(err)
	}
	push := r.pushStorage()
	defer func() { _ = push.Close() }()
	pushInto(t, from, push)
	head := b.Head().String()
	if c, err := r.Commit(t.Context(), head); err != nil || c.Hash != head {
		t.Errorf("Commit(%s) = %+v, %v", head, c, err)
	}
	if tags, err := r.Tags(t.Context()); err != nil || len(tags) != 2 {
		t.Errorf("Tags = %v, %v", tags, err)
	}
}

// TestPoolLetGoSeesPushes checks a handle the pool let go of, still held,
// shares the lock of the refs of the one opened after it, and sees what is
// pushed through that at once.
func TestPoolLetGoSeesPushes(t *testing.T) {
	from, b := build(t, git_util.Tagged)
	fs := osfs.New(t.TempDir(), osfs.WithBoundOS())
	for _, rel := range []string{"dst.git", "other.git"} {
		if err := Init(fs, rel); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPool(fs, Limits{OpenRepositories: 1})
	old, err := p.Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	// Read once before: the handle knows the packs there are then.
	if _, err := old.Blob(t.Context(), plumbing.ZeroHash.String(), 0); !errors.Is(err, ErrNotBlob) {
		t.Fatal(err)
	}
	if _, err := p.Open("other.git"); err != nil { // dst.git is let go of
		t.Fatal(err)
	}
	r, err := p.Open("dst.git")
	if err != nil || r == old {
		t.Fatalf("Open = %p, %v; want a new handle", r, err)
	}
	if r.storage.mu != old.storage.mu {
		t.Error("the handles lock their refs apart")
	}
	push := r.pushStorage()
	defer func() { _ = push.Close() }()
	pushInto(t, from, push)
	head := b.Head().String()
	if c, err := old.Commit(t.Context(), head); err != nil || c.Hash != head {
		t.Errorf("through the one let go of, Commit(%s) = %+v, %v", head, c, err)
	}

	// Forgotten, the repository at the path is another's.
	p.Forget("dst.git")
	again, err := p.Open("dst.git")
	if err != nil {
		t.Fatal(err)
	}
	if again.storage.mu == r.storage.mu {
		t.Error("a handle opened once forgotten shares the lock of those before")
	}
}

// TestPoolLockKept checks a path's lock is kept while it is held or waited
// for, and no longer.
func TestPoolLockKept(t *testing.T) {
	p := NewPool(memfs.New(), Limits{})
	unlock, err := p.Lock(t.Context(), "a.git")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := p.Lock(ctx, "a.git"); err == nil {
		t.Fatal("Lock while locked, its context done, took it")
	}
	if n := len(p.locks); n != 1 {
		t.Errorf("%d locks kept while one is held", n)
	}
	unlock()
	if n := len(p.locks); n != 0 {
		t.Errorf("%d locks kept once none is held", n)
	}
}

// TestPoolLimits checks a pool's repositories share its slots, as many as
// its limits say, a handle of its own none; and that a pool without
// limits keeps every repository open.
func TestPoolLimits(t *testing.T) {
	fs := memfs.New()
	for i := range 3 {
		if err := Init(fs, fmt.Sprint(i)); err != nil {
			t.Fatal(err)
		}
	}
	p := NewPool(fs, Limits{
		Work:        1,
		Fetches:     2,
		Pushes:      3,
		RenameLimit: 7,
	})
	for i := range 3 {
		r, err := p.Open(fmt.Sprint(i))
		if err != nil {
			t.Fatal(err)
		}
		if r.bounds != p.bounds {
			t.Errorf("%d: the repository's bounds are not its pool's", i)
		}
	}
	b := p.bounds
	if b.work.Cap() != 1 || b.fetch.Cap() != 2 || b.push.Cap() != 3 || p.Fetches() != b.fetch {
		t.Errorf("slots %d, %d, %d; want 1, 2, 3", b.work.Cap(), b.fetch.Cap(), b.push.Cap())
	}
	if got := contentRenames(b.renameLimit).RenameLimit; got != 7 {
		t.Errorf("RenameLimit = %d, want 7", got)
	}
	if n := len(p.open); n != 3 {
		t.Errorf("%d kept open, want every one, 3", n)
	}

	r, err := Open(fs, "0")
	if err != nil {
		t.Fatal(err)
	}
	if r.bounds != (bounds{}) {
		t.Errorf("a handle of its own is bounded: %+v", r.bounds)
	}
}
