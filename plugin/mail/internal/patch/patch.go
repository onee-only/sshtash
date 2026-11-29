// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package patch applies a series of patches to a tree, in memory, to show
// what they would do to it: nothing is written. A hunk whose lines are
// not where it says is looked for nearby, as git apply does (with no fuzz:
// its lines must all be there); one that is not found is reported, with
// the lines where it was looked for.
package patch

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"
)

// Source is the tree patches are applied to.
type Source interface {
	// File is the file at path: its content, and whether it is there. An
	// error is no answer: a file too large to read, say.
	File(ctx context.Context, path string) ([]byte, bool, error)
}

// Patch is a patch of a series.
type Patch struct {
	Index int
	Title string
	Diff  string
}

// Status is what the series did to a file.
type Status int

const (
	Modified Status = iota
	Added
	Deleted
	Renamed
)

// File is a file the series changes: its content before (in the tree) and
// after.
type File struct {
	Path, From string // From: the path before, if it was renamed
	Status     Status
	Old, New   []byte
}

// Result is what the series does to the tree, or where it fails to apply.
type Result struct {
	// Files are the files it changes, by path, if it applied.
	Files []File
	// Moved is how many hunks applied elsewhere than they said.
	Moved int
	// Failure is where it did not apply, nil if it did.
	Failure *Failure
}

// Failure is a patch of a series that did not apply.
type Failure struct {
	Patch int    // its index
	Title string // its title
	Path  string // the file it did not apply to, "" if it was no file's
	// Hunk is the hunk that did not apply (from 1), and Header its "@@"
	// line; 0 and "" if it was not one's.
	Hunk   int
	Header string
	Reason string
	// Want are the lines the hunk looked for, and Near the file's lines
	// where it said they were, from line NearStart (from 1).
	Want, Near []string
	NearStart  int
}

func (f *Failure) Error() string {
	where := fmt.Sprintf("patch %d", f.Patch)
	if f.Path != "" {
		where += " " + f.Path
	}
	if f.Hunk > 0 {
		where += fmt.Sprintf(": hunk %d (%s)", f.Hunk, strings.TrimSpace(f.Header))
	}
	return where + ": " + f.Reason
}

// near is how many lines around where a hunk was looked for a Failure
// shows.
const near = 5

// file is a file as the series has it so far.
type file struct {
	data   []byte
	exists bool
}

// Apply applies patches, in order, to src.
func Apply(ctx context.Context, src Source, patches []Patch) Result {
	a := applier{ctx: ctx, src: src, orig: map[string]file{}, now: map[string]file{}, origin: map[string]string{}}
	var res Result
	for _, p := range patches {
		if strings.TrimSpace(p.Diff) == "" {
			continue
		}
		files, _, err := gitdiff.Parse(strings.NewReader(p.Diff))
		if err != nil {
			res.Failure = &Failure{Patch: p.Index, Title: p.Title, Reason: "its diff could not be read: " + err.Error()}
			return res
		}
		for _, f := range files {
			moved, fail := a.apply(f)
			res.Moved += moved
			if fail != nil {
				fail.Patch, fail.Title = p.Index, p.Title
				res.Failure = fail
				return res
			}
		}
	}
	res.Files = a.files()
	return res
}

type applier struct {
	ctx  context.Context
	src  Source
	orig map[string]file // the tree's
	now  map[string]file // the series'
	// origin is the path in the tree a file renamed was at.
	origin map[string]string
}

// read is the file at path, as the series has it.
func (a *applier) read(path string) (file, error) {
	if f, ok := a.now[path]; ok {
		return f, nil
	}
	data, ok, err := a.src.File(a.ctx, path)
	if err != nil {
		return file{}, err
	}
	f := file{data: data, exists: ok}
	a.orig[path], a.now[path] = f, f
	return f, nil
}

// apply applies one file's diff.
func (a *applier) apply(f *gitdiff.File) (int, *Failure) {
	path := f.OldName
	if f.IsNew {
		path = f.NewName
	}
	fail := func(reason string) *Failure { return &Failure{Path: path, Reason: reason} }
	cur, err := a.read(path)
	switch {
	case err != nil:
		return 0, fail(err.Error())
	case f.IsNew && cur.exists:
		return 0, fail("it is new, and is there already")
	case !f.IsNew && !cur.exists:
		return 0, fail("it is not there")
	}
	if f.IsRename || f.IsCopy {
		dest, err := a.read(f.NewName)
		if err != nil {
			return 0, fail(err.Error())
		}
		if dest.exists {
			return 0, &Failure{Path: f.NewName, Reason: "it is there already: " + path + " is not renamed or copied to it"}
		}
	}

	out, moved := cur.data, 0
	switch {
	case f.IsBinary && f.BinaryFragment == nil:
		return 0, fail("a binary change, sent without its data (git format-patch --binary sends it)")
	case f.IsBinary:
		var b bytes.Buffer
		if err := gitdiff.Apply(&b, bytes.NewReader(cur.data), f); err != nil {
			return 0, fail("the binary change does not apply: " + err.Error())
		}
		out = b.Bytes()
	case len(f.TextFragments) > 0:
		var fl *Failure
		if out, moved, fl = applyText(cur.data, f.TextFragments); fl != nil {
			fl.Path = path
			return 0, fl
		}
	}

	switch {
	case f.IsDelete:
		if len(out) != 0 {
			return 0, fail("it is deleted, and is not as the patch has it")
		}
		a.now[path] = file{}
	case f.IsRename:
		a.now[path] = file{}
		origin := path
		if o, ok := a.origin[path]; ok {
			origin = o
			delete(a.origin, path)
		}
		a.origin[f.NewName] = origin
		a.now[f.NewName] = file{data: out, exists: true}
	case f.IsCopy:
		a.now[f.NewName] = file{data: out, exists: true}
	default:
		a.now[path] = file{data: out, exists: true}
	}
	return moved, nil
}

// files is what the series changed.
func (a *applier) files() []File {
	var out []File
	renamed := map[string]bool{}
	for path, origin := range a.origin {
		if a.orig[origin].exists && !a.now[origin].exists && a.now[path].exists {
			renamed[origin] = true
			out = append(out, File{Path: path, From: origin, Status: Renamed, Old: a.orig[origin].data, New: a.now[path].data})
		}
	}
	for path, n := range a.now {
		o := a.orig[path]
		switch {
		case renamed[path] || slices.ContainsFunc(out, func(f File) bool { return f.Path == path }):
		case o.exists && !n.exists:
			out = append(out, File{Path: path, Status: Deleted, Old: o.data})
		case !o.exists && n.exists:
			out = append(out, File{Path: path, Status: Added, New: n.data})
		case o.exists && n.exists && !bytes.Equal(o.data, n.data):
			out = append(out, File{Path: path, Status: Modified, Old: o.data, New: n.data})
		}
	}
	slices.SortFunc(out, func(a, b File) int { return strings.Compare(a.Path, b.Path) })
	return out
}

// lines splits data into its lines, each with its ending.
func lines(data []byte) []string {
	if len(data) == 0 {
		return nil
	}
	s := string(data)
	var out []string
	for s != "" {
		i := strings.IndexByte(s, '\n')
		if i < 0 {
			out = append(out, s)
			break
		}
		out = append(out, s[:i+1])
		s = s[i+1:]
	}
	return out
}

// lf is a line with a CRLF ending as with LF: mail has made a patch's
// endings LF, which a file of CRLF ones is matched against.
func lf(s string) string {
	if strings.HasSuffix(s, "\r\n") {
		return s[:len(s)-2] + "\n"
	}
	return s
}

var errNotFound = errors.New("not found")

// applyText applies a file's hunks to data: each where it says, or else
// the nearest place its lines are, after the hunk before it.
func applyText(data []byte, frags []*gitdiff.TextFragment) ([]byte, int, *Failure) {
	src := lines(data)
	crlf := len(src) > 0 && strings.HasSuffix(src[0], "\r\n")
	order := slices.Clone(frags)
	slices.SortStableFunc(order, func(a, b *gitdiff.TextFragment) int { return int(a.OldPosition - b.OldPosition) })

	var out []string
	pos, shift, moved := 0, 0, 0
	for _, frag := range order {
		var pre, post []string
		for _, l := range frag.Lines {
			if l.Old() {
				pre = append(pre, l.Line)
			}
			if l.New() {
				post = append(post, l.Line)
			}
		}
		said := int(frag.OldPosition) - 1 // 0-based
		if frag.OldLines == 0 {
			said = int(frag.OldPosition) // after that line
		}
		want := max(said+shift, pos)
		at, err := find(src, pre, pos, want)
		if err != nil {
			start := min(max(want-near, 0), len(src))
			end := min(want+len(pre)+near, len(src))
			return nil, 0, &Failure{
				Hunk: slices.Index(frags, frag) + 1, Header: frag.Header(),
				Reason: "its lines are not in the file, here or nearby", Want: pre, Near: src[start:end], NearStart: start + 1,
			}
		}
		if at != said+shift {
			moved++
		}
		shift = at - said
		out = append(out, src[pos:at]...)
		for _, l := range post {
			if crlf && strings.HasSuffix(l, "\n") && !strings.HasSuffix(l, "\r\n") {
				l = l[:len(l)-1] + "\r\n"
			}
			out = append(out, l)
		}
		pos = at + len(pre)
	}
	out = append(out, src[pos:]...)
	return []byte(strings.Join(out, "")), moved, nil
}

// find is where in src, from line from on, the lines pre are, the nearest
// to want.
func find(src, pre []string, from, want int) (int, error) {
	last := len(src) - len(pre)
	if last < from {
		return 0, errNotFound
	}
	want = min(max(want, from), last)
	matches := func(at int) bool {
		for j, l := range pre {
			if lf(src[at+j]) != lf(l) {
				return false
			}
		}
		return true
	}
	for d := 0; want-d >= from || want+d <= last; d++ {
		if at := want - d; at >= from && matches(at) {
			return at, nil
		}
		if at := want + d; d > 0 && at <= last && matches(at) {
			return at, nil
		}
	}
	return 0, errNotFound
}
