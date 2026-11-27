// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/utils/diff"
	"github.com/go-git/go-git/v6/utils/merkletrie"
	"github.com/sergi/go-diff/diffmatchpatch"
)

// A commit's diff is read in two steps: Changes lists the files it changed,
// comparing trees only, and FileDiff diffs one of them. A commit is compared
// with its first parent, as git show --first-parent does, and a root commit
// with an empty tree.
//
// go-git's context support does not reach the expensive parts. The tree walk
// honours ctx, but rename detection takes none and reads every added and
// deleted blob in full; and the line diff (utils/diff.Do) can be neither
// cancelled nor bounded in time, even through Change.PatchContext, which only
// checks ctx between files and after a file's diff is done. So ctx is checked
// between the steps here, work waits for a slot (see workSlots), and finished
// results are cached; a diff already computing runs to the end.

const (
	// changesCacheSize is how many commits' change lists a Repository keeps.
	changesCacheSize = 16
	// diffCacheSize is how many file diffs a Repository keeps.
	diffCacheSize = 64
	// diffContext is how many unchanged lines a hunk shows around changes,
	// as git does by default.
	diffContext = 3
	// renameLimit caps how many files may have been added or deleted for
	// renames to be found by content. Past it only exact renames (the same
	// blob under a new path) are found: content detection reads every such
	// blob in full and cannot be cancelled.
	renameLimit = 400
	// binarySniffLen is how much of a blob is searched for a NUL byte to
	// decide it is binary, as git does.
	binarySniffLen = 8000
)

// renameOptions finds renames as git does by default, within renameLimit.
var renameOptions = &object.DiffTreeOptions{
	DetectRenames: true,
	RenameScore:   60,
	RenameLimit:   renameLimit,
}

// ChangeStatus is what a commit did to a file.
type ChangeStatus int

const (
	ChangeModified ChangeStatus = iota
	ChangeAdded
	ChangeDeleted
	ChangeRenamed // possibly with its content changed too
)

// Letter is the status as git status --short shows it.
func (s ChangeStatus) Letter() string {
	switch s {
	case ChangeAdded:
		return "A"
	case ChangeDeleted:
		return "D"
	case ChangeRenamed:
		return "R"
	}
	return "M"
}

// Change is a file a commit changed.
type Change struct {
	Status ChangeStatus
	// From and To are the file's path before and after, From "" for an
	// added file and To "" for a deleted one.
	From, To string
	// FromHash and ToHash are its object hashes before and after, "" where
	// the path is; a submodule's name a commit in another repository.
	FromHash, ToHash string
	// FromKind and ToKind are what the file was before and after
	// (EntryFile, EntrySymlink or EntrySubmodule).
	FromKind, ToKind EntryKind
}

// Path is the file's path after the change, or before it for a deleted file.
func (c Change) Path() string {
	if c.To != "" {
		return c.To
	}
	return c.From
}

// DiffOp is what a diff line does.
type DiffOp int

const (
	DiffContext DiffOp = iota // unchanged
	DiffAdd
	DiffDelete
)

// DiffLine is a line of a hunk, without its line ending.
type DiffLine struct {
	Op   DiffOp
	Text string
}

// Hunk is a run of changed lines with diffContext unchanged lines around
// them. OldStart and NewStart are the 0-based lines it starts at in the file
// before and after, and OldCount and NewCount how many of their lines it
// spans.
type Hunk struct {
	OldStart, OldCount int
	NewStart, NewCount int
	Lines              []DiffLine
}

// FileDiff is the diff of one changed file. Binary and TooLarge files have no
// hunks.
type FileDiff struct {
	Hunks          []Hunk
	Added, Deleted int // lines
	Binary         bool
	TooLarge       bool
}

// Changes lists the files the commit rev changed, sorted by path. It returns
// ErrResolve if rev does not name a commit. See the top of this file for how
// ctx is honoured.
func (r *Repository) Changes(ctx context.Context, rev string) ([]Change, error) {
	c, err := r.commitObject(rev)
	if err != nil {
		return nil, err
	}
	key := c.Hash.String()
	if ch, ok := r.changes.get(key); ok {
		return ch, nil
	}

	release, err := acquireWork(ctx)
	if err != nil {
		return nil, err
	}
	defer release()

	tree, err := c.Tree()
	if err != nil {
		return nil, err
	}
	var parent *object.Tree // nil compares with an empty tree
	if c.NumParents() > 0 {
		p, err := c.Parent(0)
		if err != nil {
			return nil, err
		}
		if parent, err = p.Tree(); err != nil {
			return nil, err
		}
	}
	changes, err := object.DiffTreeWithOptions(ctx, parent, tree, renameOptions)
	if err != nil {
		if ctx.Err() != nil {
			return nil, ctx.Err()
		}
		return nil, err
	}

	out := make([]Change, 0, len(changes))
	for _, ch := range changes {
		action, err := ch.Action()
		if err != nil {
			return nil, err
		}
		out = append(out, changeFrom(ch, action))
	}
	sort.Slice(out, func(i, j int) bool { return out[i].Path() < out[j].Path() })
	r.changes.put(key, out)
	return out, nil
}

// changeFrom converts a go-git change. A rename is a modification whose path
// changed.
func changeFrom(ch *object.Change, action merkletrie.Action) Change {
	c := Change{
		From: ch.From.Name, To: ch.To.Name,
		FromKind: kindOf(ch.From.TreeEntry.Mode), ToKind: kindOf(ch.To.TreeEntry.Mode),
	}
	if c.From != "" {
		c.FromHash = ch.From.TreeEntry.Hash.String()
	}
	if c.To != "" {
		c.ToHash = ch.To.TreeEntry.Hash.String()
	}
	switch {
	case action == merkletrie.Insert:
		c.Status = ChangeAdded
	case action == merkletrie.Delete:
		c.Status = ChangeDeleted
	case c.From != c.To:
		c.Status = ChangeRenamed
	}
	return c
}

// kindOf is the kind of a file with mode m.
func kindOf(m filemode.FileMode) EntryKind {
	switch m {
	case filemode.Symlink:
		return EntrySymlink
	case filemode.Submodule:
		return EntrySubmodule
	}
	return EntryFile
}

// FileDiff diffs one file a commit changed, as listed by Changes. A side over
// maxSize bytes (if positive) makes the file TooLarge without being diffed.
// A submodule is shown as git shows it, as a "Subproject commit" line. See
// the top of this file for how ctx is honoured: once the line diff has
// started, it finishes.
func (r *Repository) FileDiff(ctx context.Context, c Change, maxSize int64) (FileDiff, error) {
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d", c.FromHash, c.ToHash, c.FromKind, c.ToKind)
	if d, ok := r.diffs.get(key); ok {
		return d, nil
	}

	release, err := acquireWork(ctx)
	if err != nil {
		return FileDiff{}, err
	}
	defer release()

	before, err := r.diffSide(c.FromHash, c.FromKind, maxSize)
	if err != nil {
		return FileDiff{}, err
	}
	after, err := r.diffSide(c.ToHash, c.ToKind, maxSize)
	if err != nil {
		return FileDiff{}, err
	}
	var d FileDiff
	switch {
	case before.tooLarge || after.tooLarge:
		d.TooLarge = true
	case before.binary || after.binary:
		d.Binary = true
	default:
		if err := ctx.Err(); err != nil {
			return FileDiff{}, err
		}
		// Not cancellable, and not bounded in time (see the top of this
		// file).
		d = hunksOf(diff.Do(before.text, after.text))
	}
	r.diffs.put(key, d)
	return d, nil
}

// diffContent is one side of a file diff.
type diffContent struct {
	text             string
	binary, tooLarge bool
}

// diffSide reads one side of a file diff: nothing for "" (the file did not
// exist), the "Subproject commit" line for a submodule, else the blob.
func (r *Repository) diffSide(hash string, kind EntryKind, maxSize int64) (diffContent, error) {
	switch {
	case hash == "":
		return diffContent{}, nil
	case kind == EntrySubmodule:
		return diffContent{text: "Subproject commit " + hash + "\n"}, nil
	}
	data, err := r.Blob(hash, maxSize)
	if errors.Is(err, ErrTooLarge) {
		return diffContent{tooLarge: true}, nil
	}
	if err != nil {
		return diffContent{}, err
	}
	if IsBinary(data) {
		return diffContent{binary: true}, nil
	}
	return diffContent{text: string(data)}, nil
}

// IsBinary reports whether content should not be shown as text: it has a NUL
// byte near the start (git's test), or it is not valid UTF-8.
func IsBinary(content []byte) bool {
	return bytes.IndexByte(content[:min(len(content), binarySniffLen)], 0) >= 0 || !utf8.Valid(content)
}

// hunksOf groups a line diff into hunks: each run of changed lines with
// diffContext unchanged lines around it, runs closer than twice that merged.
func hunksOf(diffs []diffmatchpatch.Diff) FileDiff {
	var d FileDiff
	var lines []DiffLine
	for _, df := range diffs {
		op := DiffContext
		switch df.Type {
		case diffmatchpatch.DiffInsert:
			op = DiffAdd
		case diffmatchpatch.DiffDelete:
			op = DiffDelete
		}
		for _, text := range splitLines(df.Text) {
			lines = append(lines, DiffLine{Op: op, Text: text})
		}
	}

	// before[i] and after[i] are how many lines of each side come before
	// lines[i].
	before, after := make([]int, len(lines)+1), make([]int, len(lines)+1)
	for i, l := range lines {
		before[i+1], after[i+1] = before[i], after[i]
		switch l.Op {
		case DiffContext:
			before[i+1]++
			after[i+1]++
		case DiffDelete:
			before[i+1]++
			d.Deleted++
		case DiffAdd:
			after[i+1]++
			d.Added++
		}
	}

	for i := 0; i < len(lines); {
		for i < len(lines) && lines[i].Op == DiffContext {
			i++
		}
		if i == len(lines) {
			break
		}
		start, end := max(i-diffContext, 0), i // end: the last changed line
		for j := i + 1; j < len(lines); j++ {
			if lines[j].Op != DiffContext {
				end = j
			} else if j-end > 2*diffContext {
				break
			}
		}
		stop := min(end+diffContext+1, len(lines))
		d.Hunks = append(d.Hunks, Hunk{
			OldStart: before[start], OldCount: before[stop] - before[start],
			NewStart: after[start], NewCount: after[stop] - after[start],
			Lines: lines[start:stop:stop],
		})
		i = stop
	}
	return d
}

// splitLines splits text into its lines, without their endings; a final
// line ending does not start another line.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
