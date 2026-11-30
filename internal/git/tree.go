// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"fmt"
	"io"
	"path"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// ErrPathNotFound is returned when a path does not exist in a revision's tree.
var ErrPathNotFound = errors.New("git: path not found")

// ErrNotBlob is returned by Blob when the hash does not name a blob in the
// repository (it is malformed, missing, or another kind of object).
var ErrNotBlob = errors.New("git: not a blob")

// ErrTooLarge is returned by Blob when a file exceeds the requested size cap.
var ErrTooLarge = errors.New("git: file too large")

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

// Tree lists the entries directly under dir at the given revision. An empty
// dir (or ".") lists the repository root. Entries are sorted directories
// first, then files, each group alphabetically. It returns ErrPathNotFound if
// dir does not exist or is not a directory, and ErrResolve if rev does not
// name a commit.
func (r *Repository) Tree(ctx context.Context, rev, dir string) ([]TreeEntry, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	commit, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	root, err := commit.Tree()
	if err != nil {
		return nil, err
	}

	base := cleanTreePath(dir)
	tree := root
	if base != "" {
		tree, err = root.Tree(base)
		if err != nil {
			if errors.Is(err, object.ErrDirectoryNotFound) || errors.Is(err, plumbing.ErrObjectNotFound) {
				return nil, errors.Join(ErrPathNotFound, err)
			}
			return nil, err
		}
	}

	entries := make([]TreeEntry, 0, len(tree.Entries))
	for _, e := range tree.Entries {
		entry := TreeEntry{
			Name: e.Name,
			Path: joinTreePath(base, e.Name),
			Kind: EntryFile,
			Hash: e.Hash.String(),
		}
		switch e.Mode {
		case filemode.Dir:
			entry.Kind = EntryDir
		case filemode.Symlink:
			entry.Kind = EntrySymlink
		case filemode.Submodule:
			entry.Kind = EntrySubmodule
		}
		entries = append(entries, entry)
	}

	sortEntries(entries)
	return entries, nil
}

// Blob returns the content of the blob with the given hash, as found in a
// TreeEntry. Blobs are addressed by content, so no revision or path is
// involved. A positive maxSize caps how large a blob may be read: a larger one
// returns ErrTooLarge without its content being loaded. It returns ErrNotBlob
// if hash does not name a blob in this repository. Reading stops when ctx is
// done.
func (r *Repository) Blob(ctx context.Context, hash string, maxSize int64) ([]byte, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	id, ok := plumbing.FromHex(hash)
	if !ok {
		return nil, fmt.Errorf("%w: malformed hash %q", ErrNotBlob, hash)
	}
	if maxSize > 0 {
		// Asked first, as loading the object to learn its size would load a
		// delta-compressed one whole.
		size, err := r.repo.Storer.EncodedObjectSize(id)
		if err != nil {
			if errors.Is(err, plumbing.ErrObjectNotFound) {
				return nil, errors.Join(ErrNotBlob, err)
			}
			return nil, err
		}
		if size > maxSize {
			return nil, fmt.Errorf("%w: blob %s is %d bytes (limit %d)", ErrTooLarge, hash, size, maxSize)
		}
	}
	blob, err := r.repo.BlobObject(id)
	if err != nil {
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			return nil, errors.Join(ErrNotBlob, err)
		}
		return nil, err
	}
	if maxSize > 0 && blob.Size > maxSize {
		return nil, fmt.Errorf("%w: blob %s is %d bytes (limit %d)", ErrTooLarge, hash, blob.Size, maxSize)
	}

	reader, err := blob.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	var src io.Reader = ctxReader{ctx, reader}
	if maxSize > 0 {
		// The header size was checked above; the limit also guards against
		// an object whose content is longer than its header claims.
		src = io.LimitReader(src, maxSize+1)
	}
	content, err := io.ReadAll(src)
	if err != nil {
		return nil, err
	}
	if maxSize > 0 && int64(len(content)) > maxSize {
		return nil, fmt.Errorf("%w: blob %s exceeds %d bytes", ErrTooLarge, hash, maxSize)
	}
	return content, nil
}

// Trees lists the trees of revisions, as a Repository does.
type Trees interface {
	Tree(ctx context.Context, rev, dir string) ([]TreeEntry, error)
}

// Locate finds the entry at p in rev's tree, of any kind, by listing its
// directory in src; the root, "", is a directory with no hash. It returns
// ErrPathNotFound if rev has nothing at p.
func Locate(ctx context.Context, src Trees, rev, p string) (TreeEntry, error) {
	p = cleanTreePath(p)
	if p == "" {
		return TreeEntry{Kind: EntryDir}, nil
	}
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	entries, err := src.Tree(ctx, rev, dir)
	if err != nil {
		return TreeEntry{}, err
	}
	for _, e := range entries {
		if e.Path == p {
			return e, nil
		}
	}
	return TreeEntry{}, fmt.Errorf("%w: %s", ErrPathNotFound, p)
}

// WriteBlob writes the content of the blob with the given hash to w, as it
// is read: a blob of any size. It returns ErrNotBlob if hash does not name a
// blob in this repository. Writing stops when ctx is done.
func (r *Repository) WriteBlob(ctx context.Context, hash string, w io.Writer) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	id, ok := plumbing.FromHex(hash)
	if !ok {
		return fmt.Errorf("%w: malformed hash %q", ErrNotBlob, hash)
	}
	blob, err := r.repo.BlobObject(id)
	if err != nil {
		if errors.Is(err, plumbing.ErrObjectNotFound) {
			return errors.Join(ErrNotBlob, err)
		}
		return err
	}
	reader, err := blob.Reader()
	if err != nil {
		return err
	}
	defer reader.Close()
	_, err = io.Copy(w, ctxReader{ctx, reader})
	return err
}

// ctxReader reads from r until ctx is done.
type ctxReader struct {
	ctx context.Context
	r   io.Reader
}

func (c ctxReader) Read(p []byte) (int, error) {
	if err := c.ctx.Err(); err != nil {
		return 0, err
	}
	return c.r.Read(p)
}

// cleanTreePath normalises a tree path to a clean, slash-rooted-relative form:
// leading/trailing slashes and "." segments are removed, so "", ".", "/" all
// become "" (the root) and "/a/b/" becomes "a/b".
func cleanTreePath(p string) string {
	cleaned := path.Clean("/" + p)
	return cleaned[1:] // drop the leading slash; "/" -> ""
}

// joinTreePath joins a cleaned base directory with a child name.
func joinTreePath(base, name string) string {
	if base == "" {
		return name
	}
	return base + "/" + name
}

// sortEntries orders a directory listing: directories first, then files, each
// group sorted by name.
func sortEntries(entries []TreeEntry) {
	sort.Slice(entries, func(i, j int) bool {
		if a, b := entries[i].Kind == EntryDir, entries[j].Kind == EntryDir; a != b {
			return a
		}
		return entries[i].Name < entries[j].Name
	})
}
