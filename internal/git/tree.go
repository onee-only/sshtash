// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"io"
	"path"
	"sort"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
)

// ErrPathNotFound is returned when a path does not exist in a revision's tree.
var ErrPathNotFound = errors.New("git: path not found")

// EntryKind distinguishes a file from a directory in a tree listing.
type EntryKind int

const (
	// EntryFile is a regular file (or any non-directory entry such as a
	// symlink or submodule, which the browser treats as a leaf).
	EntryFile EntryKind = iota
	// EntryDir is a subdirectory.
	EntryDir
)

// TreeEntry is a single entry in a directory listing at a revision.
type TreeEntry struct {
	// Name is the entry's base name within its directory.
	Name string
	// Path is the entry's full slash-separated path from the repository root.
	Path string
	// Kind is whether the entry is a file or a directory.
	Kind EntryKind
	// Size is the file's size in bytes. It is 0 for directories.
	Size int64
}

// Tree lists the entries directly under dir at the given revision. An empty
// dir (or ".") lists the repository root. Entries are sorted directories
// first, then files, each group alphabetically. It returns ErrPathNotFound if
// dir does not exist or is not a directory, and ErrResolve if rev does not
// name a commit.
func (r *Repository) Tree(rev, dir string) ([]TreeEntry, error) {
	commit, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	root, err := commit.Tree()
	if err != nil {
		return nil, err
	}

	tree := root
	if clean := cleanTreePath(dir); clean != "" {
		tree, err = root.Tree(clean)
		if err != nil {
			if errors.Is(err, object.ErrDirectoryNotFound) || errors.Is(err, plumbing.ErrObjectNotFound) {
				return nil, errors.Join(ErrPathNotFound, err)
			}
			return nil, err
		}
	}

	base := cleanTreePath(dir)
	entries := make([]TreeEntry, 0, len(tree.Entries))
	for _, e := range tree.Entries {
		entry := TreeEntry{
			Name: e.Name,
			Path: joinTreePath(base, e.Name),
			Kind: EntryFile,
		}
		if e.Mode == filemode.Dir {
			entry.Kind = EntryDir
		} else {
			entry.Size = r.blobSize(e.Hash)
		}
		entries = append(entries, entry)
	}

	sortEntries(entries)
	return entries, nil
}

// Blob returns the raw content of the file at the given path and revision. It
// returns ErrPathNotFound if the path does not exist or is not a file, and
// ErrResolve if rev does not name a commit.
func (r *Repository) Blob(rev, file string) ([]byte, error) {
	commit, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	f, err := commit.File(cleanTreePath(file))
	if err != nil {
		if errors.Is(err, object.ErrFileNotFound) {
			return nil, errors.Join(ErrPathNotFound, err)
		}
		return nil, err
	}

	reader, err := f.Reader()
	if err != nil {
		return nil, err
	}
	defer reader.Close()

	content, err := io.ReadAll(reader)
	if err != nil {
		return nil, err
	}
	return content, nil
}

// blobSize returns the stored size of a blob without decoding its content, or
// 0 if the object cannot be read. The size comes from the object header, so it
// is cheap even for large blobs.
func (r *Repository) blobSize(hash plumbing.Hash) int64 {
	obj, err := r.repo.Storer.EncodedObject(plumbing.BlobObject, hash)
	if err != nil {
		return 0
	}
	return obj.Size()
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
		if entries[i].Kind != entries[j].Kind {
			return entries[i].Kind == EntryDir
		}
		return entries[i].Name < entries[j].Name
	})
}
