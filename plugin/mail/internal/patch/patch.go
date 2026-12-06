// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package patch reads the diffs of a series of patches as they were sent,
// to show them: they are applied to nothing, and no repository is read.
package patch

import (
	"fmt"
	"strings"

	"github.com/bluekeyes/go-gitdiff/gitdiff"

	"github.com/onee-only/sshtash/plugin/tui"
)

// Patch is a patch of a series.
type Patch struct {
	Index int
	Title string
	Diff  string
}

// Files is the files patches change, as each patch sent its diff of them,
// in order: a file the series changes more than once is there once for
// each patch that does. A binary change is there with its data unread.
func Files(patches []Patch) ([]tui.DiffFile, error) {
	var out []tui.DiffFile
	for _, p := range patches {
		if strings.TrimSpace(p.Diff) == "" {
			continue
		}
		files, _, err := gitdiff.Parse(strings.NewReader(p.Diff))
		if err != nil {
			return nil, fmt.Errorf("patch %d: its diff could not be read: %w", p.Index, err)
		}
		for _, f := range files {
			out = append(out, file(f))
		}
	}
	return out, nil
}

// file is f, a file's diff.
func file(f *gitdiff.File) tui.DiffFile {
	d := tui.DiffFile{Path: f.NewName, Status: tui.ChangeModified, Binary: f.IsBinary}
	switch {
	case f.IsNew || f.IsCopy:
		d.Status = tui.ChangeAdded
	case f.IsDelete:
		d.Path, d.Status = f.OldName, tui.ChangeDeleted
	case f.IsRename:
		d.From, d.Status = f.OldName, tui.ChangeRenamed
	}
	if f.IsBinary {
		return d
	}
	d.Hunks = make([]tui.DiffHunk, 0, len(f.TextFragments))
	for _, frag := range f.TextFragments {
		h := tui.DiffHunk{
			OldStart: start(frag.OldPosition, frag.OldLines), OldCount: int(frag.OldLines),
			NewStart: start(frag.NewPosition, frag.NewLines), NewCount: int(frag.NewLines),
			Lines: make([]tui.DiffLine, 0, len(frag.Lines)),
		}
		for _, l := range frag.Lines {
			op := tui.DiffContext
			switch l.Op {
			case gitdiff.OpAdd:
				op = tui.DiffAdd
			case gitdiff.OpDelete:
				op = tui.DiffDelete
			}
			h.Lines = append(h.Lines, tui.DiffLine{Op: op, Text: strings.TrimSuffix(l.Line, "\n")})
		}
		d.Hunks = append(d.Hunks, h)
	}
	return d
}

// start is a hunk's side, from line pos (from 1) for count lines, as it
// starts from 0: git names the line before an empty side, which is where
// it starts. A diff saying a side with lines starts at line 0, before the
// first, has it start at the first.
func start(pos, count int64) int {
	if count == 0 {
		return int(pos)
	}
	return int(max(pos-1, 0))
}
