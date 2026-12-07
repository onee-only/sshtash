// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
)

// openTabDiff shows the diff the plugin tab i asked for, over it, if it is
// the tab shown.
func (m Model) openTabDiff(i int, msg ext.DiffMsg) (Model, tea.Cmd) {
	if j, ok := m.pluginShown(); !ok || j != i {
		return m, nil
	}
	var cmd tea.Cmd
	m.diff, cmd = m.diff.OpenFixed(tabFiles(msg.Files), msg.Title)
	return m, cmd
}

// sent reports whether f is its diff, not its content.
func sent(f ext.DiffFile) bool { return f.Hunks != nil || f.Binary }

// tabFiles are the files a plugin tab asked the screen to show the diff
// of (ext.DiffMsg), read as a repository's diff is.
type tabFiles []ext.DiffFile

func (f tabFiles) Compare(context.Context, string, string, bool) (git.Comparison, error) {
	cmp := git.Comparison{
		Head:    "fixed",
		Changes: make([]git.Change, len(f)),
	}
	for i, file := range f {
		c := git.Change{
			Status:   gitStatus[file.Status],
			FromKind: git.EntryFile,
			ToKind:   git.EntryFile,
		}
		id := strconv.Itoa(i)
		switch file.Status {
		case ext.ChangeAdded:
			c.To, c.ToHash = file.Path, "new:"+id
		case ext.ChangeDeleted:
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

func (f tabFiles) FileDiff(_ context.Context, c git.Change, maxSize int64) (git.FileDiff, error) {
	// Both sides' hashes name the same file, either side's for one added
	// or deleted.
	i := f.index(c.ToHash)
	if i < 0 {
		i = f.index(c.FromHash)
	}
	if i < 0 {
		return git.FileDiff{}, nil
	}
	if sent(f[i]) {
		return hunksDiff(f[i], maxSize), nil
	}
	var old, new []byte
	if c.FromHash != "" {
		old = f[i].Old
	}
	if c.ToHash != "" {
		new = f[i].New
	}
	return git.DiffContent(old, new, maxSize), nil
}

// index is the file the hash Compare gave names, -1 for none.
func (f tabFiles) index(hash string) int {
	if len(hash) < 5 {
		return -1
	}
	i, err := strconv.Atoi(hash[4:])
	if err != nil || i < 0 || i >= len(f) {
		return -1
	}
	return i
}

// gitStatus and gitOp are git's of the statuses and the ops.
var (
	gitStatus = map[ext.ChangeStatus]git.ChangeStatus{
		ext.ChangeModified: git.ChangeModified,
		ext.ChangeAdded:    git.ChangeAdded,
		ext.ChangeDeleted:  git.ChangeDeleted,
		ext.ChangeRenamed:  git.ChangeRenamed,
	}
	gitOp = map[ext.DiffOp]git.DiffOp{
		ext.DiffContext: git.DiffContext,
		ext.DiffAdd:     git.DiffAdd,
		ext.DiffDelete:  git.DiffDelete,
	}
)

// hunksDiff is the diff of a file that is its hunks: TooLarge, as a
// file's content would be, if their lines are over maxSize bytes (if
// positive).
func hunksDiff(f ext.DiffFile, maxSize int64) git.FileDiff {
	if f.Binary {
		return git.FileDiff{Binary: true}
	}
	if maxSize > 0 {
		var size int64
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				size += int64(len(l.Text)) + 1
			}
		}
		if size > maxSize {
			return git.FileDiff{TooLarge: true}
		}
	}
	d := git.FileDiff{Hunks: make([]git.Hunk, len(f.Hunks))}
	for i, h := range f.Hunks {
		lines := make([]git.DiffLine, len(h.Lines))
		for j, l := range h.Lines {
			lines[j] = git.DiffLine{
				Op:   gitOp[l.Op],
				Text: l.Text,
			}
			switch l.Op {
			case ext.DiffAdd:
				d.Added++
			case ext.DiffDelete:
				d.Deleted++
			}
		}
		d.Hunks[i] = git.Hunk{
			OldStart: h.OldStart,
			OldCount: h.OldCount,
			NewStart: h.NewStart,
			NewCount: h.NewCount,
			Lines:    lines,
		}
	}
	return d
}
