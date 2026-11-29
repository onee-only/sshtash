// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/diff"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
)

// ChangeStatus is what a diff did to a file.
type ChangeStatus = git.ChangeStatus

// The statuses of a DiffFile.
const (
	ChangeModified = git.ChangeModified
	ChangeAdded    = git.ChangeAdded
	ChangeDeleted  = git.ChangeDeleted
	ChangeRenamed  = git.ChangeRenamed
)

// DiffFile is a file a DiffView shows the diff of: its content before and
// after, which need be no repository's.
type DiffFile struct {
	// Path is the file's path after, or before for a deleted one; From
	// its path before, if it was renamed.
	Path, From string
	Status     ChangeStatus
	// Old and New are its content before and after: Old is not read for
	// an added file, nor New for a deleted one.
	Old, New []byte
}

// DiffView is the screen's diff, for a tab to show in itself: a list of
// files, and one file's diff at a time, as a commit's are shown. It is a
// value, as a Tab is. esc and q step back within it, from a file to the
// list and from the list out: then it is no longer Open, and the tab shows
// what it did before (a tab with a DiffView open is Nested, see Nester).
type DiffView struct {
	m             diff.Model
	width, height int
}

// NewDiffView is an open DiffView of files, title saying what they are a
// diff of, with the styles of th; its command lists them, and its work is
// done in ctx (the tab's).
func NewDiffView(ctx context.Context, th Theme, title string, files []DiffFile) (DiffView, tea.Cmd) {
	m := diff.New(ctx, diff.Styles{
		Note: th.Note, Subject: th.Subject, Hash: th.Hash, Rule: th.Rule, Path: th.Path, File: th.File,
		Renamed: th.Renamed, Cursor: th.Cursor, Add: th.Add, Delete: th.Delete, Hunk: th.Hunk, LineNumber: th.LineNumber,
	})
	m, cmd := m.OpenFixed(fixedFiles(files), title) //nolint:contextcheck // its jobs run in ctx, given New
	return DiffView{m: m}, cmd
}

// Open reports whether the view is open: not stepped out of.
func (v DiffView) Open() bool { return v.m.IsOpen() }

// SetSize sets the size the view is drawn at, its bar included.
func (v DiffView) SetSize(width, height int) DiffView {
	v.width, v.height = width, height
	return v.resize()
}

func (v DiffView) resize() DiffView {
	v.m = v.m.SetSize(v.width, max(v.height-v.m.BarHeight(), 1))
	return v
}

// Update handles a key, or a reply to its commands.
func (v DiffView) Update(msg tea.Msg) (DiffView, tea.Cmd) {
	var cmd, work tea.Cmd
	v.m, cmd = v.m.Update(msg)
	v = v.resize()
	v.m, work = v.m.Work()
	return v, tea.Batch(cmd, work)
}

// View draws the view: the bar saying what is shown, and it.
func (v DiffView) View() string {
	if !v.m.IsOpen() {
		return ""
	}
	return v.m.Bar("") + "\n" + v.m.View()
}

// Hints are the view's key hints.
func (v DiffView) Hints() []Hint { return v.m.Hints() }

// DiffCount is how many lines the diff of old to new adds and deletes, as
// a DiffView counts them; 0 and 0 for binary content, or over size bytes
// (if positive).
func DiffCount(old, new []byte, size int64) (added, deleted int) {
	d := git.DiffContent(old, new, size)
	return d.Added, d.Deleted
}

// fixedFiles is files, read as a repository's diff is.
type fixedFiles []DiffFile

func (f fixedFiles) Compare(context.Context, string, string, bool) (git.Comparison, error) {
	cmp := git.Comparison{Head: "fixed", Changes: make([]git.Change, len(f))}
	for i, file := range f {
		c := git.Change{Status: file.Status, FromKind: git.EntryFile, ToKind: git.EntryFile}
		id := strconv.Itoa(i)
		switch file.Status {
		case ChangeAdded:
			c.To, c.ToHash = file.Path, "new:"+id
		case ChangeDeleted:
			c.From, c.FromHash = file.Path, "old:"+id
		default:
			c.From, c.To, c.FromHash, c.ToHash = file.Path, file.Path, "old:"+id, "new:"+id
			if file.From != "" {
				c.From = file.From
			}
		}
		cmp.Changes[i] = c
	}
	return cmp, nil
}

func (f fixedFiles) FileDiff(_ context.Context, c git.Change, maxSize int64) (git.FileDiff, error) {
	side := func(hash string) []byte {
		if len(hash) < 5 {
			return nil
		}
		i, err := strconv.Atoi(hash[4:])
		if err != nil || i >= len(f) {
			return nil
		}
		if hash[:4] == "old:" {
			return f[i].Old
		}
		return f[i].New
	}
	return git.DiffContent(side(c.FromHash), side(c.ToHash), min(maxSize, browse.MaxBlobSize)), nil
}
