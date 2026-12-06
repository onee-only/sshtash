// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"sort"
	"strconv"
	"strings"
	"unicode/utf8"

	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/filemode"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/go-git/go-git/v6/utils/diff"
	"github.com/go-git/go-git/v6/utils/merkletrie"
	"github.com/sergi/go-diff/diffmatchpatch"

	"github.com/onee-only/sshtash/internal/slots"
)

// A diff is read in two steps: Compare lists the files changed between two
// commits (a commit and its first parent, or two the user chose), comparing
// trees only, and FileDiff diffs one of them.
//
// go-git's context support does not reach the expensive parts. The tree walk
// honours ctx, but rename detection takes none and reads every added and
// deleted blob in full; and the line diff (utils/diff.Do) can be neither
// cancelled nor bounded in time, even through Change.PatchContext, which only
// checks ctx between files and after a file's diff is done. So ctx is checked
// between the steps here, work waits for a slot (see slots.Work), and finished
// results are cached; a diff already computing runs to the end.

const (
	// comparesCacheSize is how many change lists (see Compare) a
	// Repository keeps, and mergeBasesCacheSize how many merge bases.
	comparesCacheSize   = 16
	mergeBasesCacheSize = 64
	// diffCacheBytes is about how much memory the file diffs a Repository
	// keeps take, at most.
	diffCacheBytes = 16 << 20
	// diffContext is how many unchanged lines a hunk shows around changes,
	// as git does by default.
	diffContext = 3
	// renameLimit caps how many files may have been added or deleted for
	// renames to be found by content, as git's diff.renameLimit does, to
	// the same default. Past it only exact renames (the same blob under a
	// new path) are found: content detection reads every such blob in full
	// and cannot be cancelled.
	renameLimit = 1000
	// binarySniffLen is how much of a blob is searched for a NUL byte to
	// decide it is binary, as git does.
	binarySniffLen = 8000
)

// renameBytes caps how large the added and deleted blobs may be, all
// together, for renames to be found by content, which reads them all in
// memory at once: past it, only exact renames are. A variable, for the
// tests.
var renameBytes int64 = 64 << 20

// renameOptions finds renames as git does by default, within renameLimit;
// exactRenames, only those of a blob the same under a new path.
var (
	renameOptions = &object.DiffTreeOptions{
		DetectRenames: true,
		RenameScore:   60,
		RenameLimit:   renameLimit,
	}
	exactRenames = &object.DiffTreeOptions{
		DetectRenames:    true,
		OnlyExactRenames: true,
	}
)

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

// size is about how much memory d takes.
func (d FileDiff) size() int {
	const line = 40 // a DiffLine, without its text
	n := 64
	for _, h := range d.Hunks {
		n += 64
		for _, l := range h.Lines {
			n += line + len(l.Text)
		}
	}
	return n
}

// Changes lists the files the commit rev changed, compared with its first
// parent, sorted by path. It is Compare with no base.
func (r *Repository) Changes(ctx context.Context, rev string) ([]Change, error) {
	c, err := r.Compare(ctx, "", rev, false)
	return c.Changes, err
}

// Comparison is what Compare found: the files changed from Base to Head.
type Comparison struct {
	// Base is the commit compared from, "" for an empty tree (the parent
	// of a root commit), and Head the commit compared to.
	Base, Head string
	// MergeBase reports Base is the merge base of the requested base and
	// Head (three dots).
	MergeBase bool
	// Linear reports the requested base is an ancestor of Head: it is its
	// own merge base, so both ways of comparing are the same.
	Linear bool
	// Unrelated reports the requested base and Head share no history;
	// they are then compared directly, even when asked for three dots.
	Unrelated bool
	// Changes are the changed files, sorted by path.
	Changes []Change
}

// Compare lists the files changed between two commits. With base "" it
// compares head with its first parent (a root commit with an empty tree), as
// git show --first-parent does. Otherwise it compares the commit base with
// head (git diff base..head), or with mergeBase the commit where head's
// history left base's (git diff base...head): what head brought since. It
// returns ErrResolve if base or head does not name a commit. See the top of
// this file for how ctx is honoured; finding a merge base cannot be
// cancelled either.
func (r *Repository) Compare(ctx context.Context, base, head string, mergeBase bool) (Comparison, error) {
	hc, err := r.commitObject(head)
	if err != nil {
		return Comparison{}, err
	}
	var bc *object.Commit
	if base != "" {
		if bc, err = r.commitObject(base); err != nil {
			return Comparison{}, err
		}
	}
	key := hc.Hash.String()
	if bc != nil {
		key += "\x00" + bc.Hash.String() + "\x00" + strconv.FormatBool(mergeBase)
	}
	if c, ok := r.compares.get(key); ok {
		return c, nil
	}

	release, err := slots.Work.Acquire(ctx)
	if err != nil {
		return Comparison{}, err
	}
	defer release()

	cmp := Comparison{Head: hc.Hash.String()}
	from := bc
	switch {
	case bc == nil && hc.NumParents() > 0:
		if from, err = hc.Parent(0); err != nil {
			return Comparison{}, err
		}
	case bc != nil:
		mb, err := r.mergeBase(bc, hc)
		if err != nil {
			return Comparison{}, err
		}
		cmp.Linear, cmp.Unrelated = mb == bc.Hash, mb.IsZero()
		if mergeBase && !mb.IsZero() {
			if from, err = r.repo.CommitObject(mb); err != nil {
				return Comparison{}, err
			}
			cmp.MergeBase = true
		}
	}
	if err := ctx.Err(); err != nil {
		return Comparison{}, err
	}

	var fromTree *object.Tree // nil compares with an empty tree
	if from != nil {
		cmp.Base = from.Hash.String()
		if fromTree, err = from.Tree(); err != nil {
			return Comparison{}, err
		}
	}
	tree, err := hc.Tree()
	if err != nil {
		return Comparison{}, err
	}
	changes, err := object.DiffTreeWithOptions(ctx, fromTree, tree, &object.DiffTreeOptions{})
	if err == nil {
		changes, err = object.DetectRenames(changes, r.renameOptions(changes))
	}
	if err != nil {
		if ctx.Err() != nil {
			return Comparison{}, ctx.Err()
		}
		return Comparison{}, err
	}
	cmp.Changes = make([]Change, 0, len(changes))
	for _, ch := range changes {
		action, err := ch.Action()
		if err != nil {
			return Comparison{}, err
		}
		cmp.Changes = append(cmp.Changes, changeFrom(ch, action))
	}
	sort.Slice(cmp.Changes, func(i, j int) bool { return cmp.Changes[i].Path() < cmp.Changes[j].Path() })
	r.compares.put(key, cmp)
	return cmp, nil
}

// renameOptions is how renames are found among changes: by content, unless
// the blobs added and deleted are over renameBytes, all together, or their
// sizes cannot be read.
func (r *Repository) renameOptions(changes object.Changes) *object.DiffTreeOptions {
	var total int64
	for _, ch := range changes {
		action, err := ch.Action()
		if err != nil {
			return exactRenames
		}
		var e object.ChangeEntry
		switch action {
		case merkletrie.Insert:
			e = ch.To
		case merkletrie.Delete:
			e = ch.From
		default:
			continue
		}
		if !e.TreeEntry.Mode.IsFile() {
			continue
		}
		size, err := r.repo.Storer.EncodedObjectSize(e.TreeEntry.Hash)
		if err != nil {
			return exactRenames
		}
		if total += size; total > renameBytes {
			return exactRenames
		}
	}
	return renameOptions
}

// mergeBase is the commit where b's history and h's meet, or the zero hash
// when they share none. Of several (criss-cross merges), it takes the first,
// as git diff does. go-git walks both histories for it without a context;
// the result is cached.
func (r *Repository) mergeBase(b, h *object.Commit) (plumbing.Hash, error) {
	key := b.Hash.String() + "\x00" + h.Hash.String()
	if mb, ok := r.mergeBases.get(key); ok {
		return mb, nil
	}
	bases, err := b.MergeBase(h)
	if err != nil {
		return plumbing.ZeroHash, err
	}
	var mb plumbing.Hash
	if len(bases) > 0 {
		mb = bases[0].Hash
	}
	r.mergeBases.put(key, mb)
	return mb, nil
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
	key := fmt.Sprintf("%s\x00%s\x00%d\x00%d\x00%d", c.FromHash, c.ToHash, c.FromKind, c.ToKind, maxSize)
	if d, ok := r.diffs.get(key); ok {
		return d, nil
	}

	release, err := slots.Work.Acquire(ctx)
	if err != nil {
		return FileDiff{}, err
	}
	defer release()

	before, err := r.diffSide(ctx, c.FromHash, c.FromKind, maxSize)
	if err != nil {
		return FileDiff{}, err
	}
	after, err := r.diffSide(ctx, c.ToHash, c.ToKind, maxSize)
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

// DiffContent diffs two versions of a file that are not a repository's
// blobs, before and after, nil where the file is not: as FileDiff does
// blobs, a side over maxSize bytes (if positive) making it TooLarge.
func DiffContent(before, after []byte, maxSize int64) FileDiff {
	switch {
	case maxSize > 0 && (int64(len(before)) > maxSize || int64(len(after)) > maxSize):
		return FileDiff{TooLarge: true}
	case IsBinary(before) || IsBinary(after):
		return FileDiff{Binary: true}
	}
	// Not cancellable (see the top of this file).
	return hunksOf(diff.Do(string(before), string(after)))
}

// diffContent is one side of a file diff.
type diffContent struct {
	text             string
	binary, tooLarge bool
}

// diffSide reads one side of a file diff: nothing for "" (the file did not
// exist), the "Subproject commit" line for a submodule, else the blob.
func (r *Repository) diffSide(ctx context.Context, hash string, kind EntryKind, maxSize int64) (diffContent, error) {
	switch {
	case hash == "":
		return diffContent{}, nil
	case kind == EntrySubmodule:
		return diffContent{text: "Subproject commit " + hash + "\n"}, nil
	}
	data, err := r.Blob(ctx, hash, maxSize)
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
			Lines: own(lines[start:stop]),
		})
		i = stop
	}
	return d
}

// own is a copy of lines with texts of their own: the lines a hunk has are
// cut from the whole of both sides, which they would otherwise keep, as
// long as the diff is cached.
func own(lines []DiffLine) []DiffLine {
	out := make([]DiffLine, len(lines))
	for i, l := range lines {
		out[i] = DiffLine{Op: l.Op, Text: strings.Clone(l.Text)}
	}
	return out
}

// splitLines splits text into its lines, without their endings; a final
// line ending does not start another line.
func splitLines(text string) []string {
	if text == "" {
		return nil
	}
	return strings.Split(strings.TrimSuffix(text, "\n"), "\n")
}
