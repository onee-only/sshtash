// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package ext

// ChangeStatus is what a diff did to a file.
type ChangeStatus int

// The statuses of a DiffFile.
const (
	ChangeModified ChangeStatus = iota
	ChangeAdded
	ChangeDeleted
	ChangeRenamed // possibly with its content changed too
)

// DiffOp is what a DiffLine does.
type DiffOp int

// The ops of a DiffLine.
const (
	DiffContext DiffOp = iota // unchanged
	DiffAdd
	DiffDelete
)

// DiffLine is a line of a DiffHunk, without its line ending.
type DiffLine struct {
	Op   DiffOp
	Text string
}

// DiffHunk is a hunk of a DiffFile's diff: a run of changed lines with
// unchanged lines around them. OldStart and NewStart are the 0-based lines
// it starts at in the file before and after, and OldCount and NewCount how
// many of their lines it spans.
type DiffHunk struct {
	OldStart, OldCount int
	NewStart, NewCount int
	Lines              []DiffLine
}

// DiffFile is a file a DiffMsg shows the diff of, which need be no
// repository's: its content before and after, which is diffed, or else
// the diff itself, as its hunks.
type DiffFile struct {
	// Path is the file's path after, or before for a deleted one; From
	// its path before, if it was renamed.
	Path, From string
	Status     ChangeStatus
	// Old and New are its content before and after: Old is not read for
	// an added file, nor New for a deleted one. Neither is read if the
	// file has Hunks, or is Binary.
	Old, New []byte
	// Hunks are its diff as it is, shown as they are.
	Hunks []DiffHunk
	// Binary is a binary file's diff, which is not shown.
	Binary bool
}

// DiffMsg, a tab's command replying it, has the screen show the diff of
// Files over the tab, Title saying what they are a diff of (as "#3 v2 as
// sent"): a list of them, and one's diff at a time, as a commit's are
// shown, a file over the size the screen reads not diffed. esc and q step
// back within it, and out of it to the tab. A tab not shown when it
// arrives is not shown it.
type DiffMsg struct {
	Title string
	Files []DiffFile
}
