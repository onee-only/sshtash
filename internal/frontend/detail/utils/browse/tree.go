// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package browse

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"github.com/onee-only/sshtash/internal/git"
)

// Readme is a revision's README. Name is "" when the revision has none.
type Readme struct {
	Name string
	Raw  string
}

// ReadReadme finds the README at the root of rev and reads it, if not over
// maxSize bytes (see limits.Limits.FileSize). A README that cannot be read (one too
// large, say) is returned by name, with the error.
func ReadReadme(ctx context.Context, r Reader, rev string, maxSize int64) (Readme, error) {
	entries, err := r.Tree(ctx, rev, "")
	if err != nil {
		return Readme{}, err
	}
	e, ok := pickReadme(entries)
	if !ok {
		return Readme{}, nil
	}
	data, err := r.Blob(ctx, e.Hash, maxSize)
	if err != nil {
		return Readme{Name: e.Name}, err
	}
	return Readme{
		Name: e.Name,
		Raw:  string(data),
	}, nil
}

// pickReadme chooses the best README among a directory's entries: a Markdown
// README is preferred, then any file whose name is "readme" (case-insensitive,
// ignoring extension). ok is false when none is present.
func pickReadme(entries []git.TreeEntry) (readme git.TreeEntry, ok bool) {
	var fallback *git.TreeEntry
	for _, e := range entries {
		if e.Kind != git.EntryFile {
			continue
		}
		lower := strings.ToLower(e.Name)
		switch {
		case lower == "readme.md" || lower == "readme.markdown":
			return e, true
		case lower == "readme" || strings.HasPrefix(lower, "readme."):
			if fallback == nil {
				fallback = &e
			}
		}
	}
	if fallback == nil {
		return git.TreeEntry{}, false
	}
	return *fallback, true
}

// NearestDir lists dir at rev or, if rev does not have it, its nearest
// ancestor that it does, returning the directory listed. Errors other than a
// missing path are returned as they are, for dir itself.
func NearestDir(ctx context.Context, r Reader, rev, dir string) (string, []git.TreeEntry, error) {
	for {
		entries, err := r.Tree(ctx, rev, dir)
		if dir == "" || !errors.Is(err, git.ErrPathNotFound) {
			return dir, entries, err
		}
		dir = ParentDir(dir)
	}
}

// ParentDir returns the parent of a slash path, or "" at the root.
func ParentDir(p string) string {
	if i := strings.LastIndexByte(p, '/'); i >= 0 {
		return p[:i]
	}
	return ""
}

// Kind is what a file turned out to be, which decides how it is shown.
type Kind int

const (
	Text Kind = iota
	Empty
	Binary
	Symlink
	Submodule
)

// File is a file as read at a revision.
type File struct {
	Kind Kind
	Size int    // bytes
	Data []byte // the content, for Text
	// Target is the symlink's target, or the submodule's commit.
	Target string
}

// MissingError is ReadFile's error for a path that is not a file at the
// revision: it was removed, or is a directory there.
type MissingError struct {
	Path string
	// Dir is Path's nearest ancestor that the revision has.
	Dir string
}

func (e *MissingError) Error() string {
	return fmt.Sprintf("%s is not a file here; nearest directory %q", e.Path, e.Dir)
}

// ReadFile reads the file at p in rev and tells what kind it is. entry is p's
// tree entry when the caller has listed it at rev already; nil looks it up.
// A path that is not a file at rev is a *MissingError, and a file over
// maxSize bytes git.ErrTooLarge (see limits.Limits.FileSize).
func ReadFile(ctx context.Context, r Reader, rev, p string, entry *git.TreeEntry, maxSize int64) (File, error) {
	if entry == nil {
		e, err := lookup(ctx, r, rev, p)
		if err != nil {
			return File{}, err
		}
		entry = &e
	}
	if entry.Kind == git.EntrySubmodule {
		return File{
			Kind:   Submodule,
			Target: entry.Hash,
		}, nil
	}
	data, err := r.Blob(ctx, entry.Hash, maxSize)
	if err != nil {
		return File{}, err
	}
	return Classify(*entry, data), nil
}

// lookup finds the tree entry of the file at p in rev by listing its
// directory.
func lookup(ctx context.Context, r Reader, rev, p string) (git.TreeEntry, error) {
	dir := ParentDir(p)
	entries, err := r.Tree(ctx, rev, dir)
	if err != nil && !errors.Is(err, git.ErrPathNotFound) {
		return git.TreeEntry{}, err
	}
	for _, e := range entries {
		if e.Path == p && e.Kind != git.EntryDir {
			return e, nil
		}
	}
	if err != nil { // the directory is gone too
		dir, _, _ = NearestDir(ctx, r, rev, dir)
	}
	return git.TreeEntry{}, &MissingError{
		Path: p,
		Dir:  dir,
	}
}

// Classify tells what kind of file the entry e with content data is.
func Classify(e git.TreeEntry, data []byte) File {
	f := File{Size: len(data)}
	switch {
	case e.Kind == git.EntrySubmodule:
		f.Kind, f.Target = Submodule, e.Hash
	case e.Kind == git.EntrySymlink:
		f.Kind, f.Target = Symlink, string(data)
	case len(data) == 0:
		f.Kind = Empty
	case git.IsBinary(data):
		f.Kind = Binary
	default:
		f.Kind, f.Data = Text, data
	}
	return f
}
