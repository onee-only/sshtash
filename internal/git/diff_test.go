// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/object"
	"github.com/sergi/go-diff/diffmatchpatch"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// changeOf is the change to path in changes.
func changeOf(t *testing.T, changes []Change, path string) Change {
	t.Helper()
	for _, c := range changes {
		if c.Path() == path {
			return c
		}
	}
	t.Fatalf("no change to %s in %+v", path, changes)
	return Change{}
}

// TestChanges checks every way a commit changes a file is listed, sorted by
// path, a rename as one change.
func TestChanges(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	changes, err := r.Changes(context.Background(), "HEAD")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	var got []string
	for _, c := range changes {
		got = append(got, c.Status.Letter()+" "+c.From+" -> "+c.To)
	}
	want := []string{
		"A  -> added.txt",
		"D gone.txt -> ",
		"M image.bin -> image.bin",
		"R old/name.txt -> new/name.txt",
		"M poem.txt -> poem.txt",
		"M vendor/lib -> vendor/lib",
	}
	if strings.Join(got, "\n") != strings.Join(want, "\n") {
		t.Errorf("changes:\n%s\nwant:\n%s", strings.Join(got, "\n"), strings.Join(want, "\n"))
	}
	if c := changeOf(t, changes, "vendor/lib"); c.FromKind != EntrySubmodule || c.ToHash != git_util.ChangeKindsSubmoduleAfter {
		t.Errorf("submodule change = %+v", c)
	}
	if c := changeOf(t, changes, "gone.txt"); c.ToHash != "" || c.FromHash == "" {
		t.Errorf("deleted change = %+v, want only a before", c)
	}
}

// TestChangesRoot checks a root commit lists every file as added.
func TestChangesRoot(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	changes, err := r.Changes(context.Background(), "HEAD~1")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(changes) != 5 {
		t.Fatalf("%d changes, want the 5 files", len(changes))
	}
	for _, c := range changes {
		if c.Status != ChangeAdded {
			t.Errorf("%s: %s, want added", c.Path(), c.Status.Letter())
		}
	}
}

// TestChangesMerge checks a merge commit is compared with its first parent.
func TestChangesMerge(t *testing.T) {
	r := openBuilt(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := git_util.NewBareRepo(fs, rel).Write("a.txt", "a\n").Commit("base")
		main := b.DefaultBranch()
		return b.Branch("topic").Write("topic.txt", "t\n").Commit("on topic").
			Checkout(main).Write("main.txt", "m\n").Commit("on main").
			Write("topic.txt", "t\n").CommitMerge("topic", "merge topic")
	})
	changes, err := r.Changes(context.Background(), "HEAD")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	if len(changes) != 1 || changes[0].To != "topic.txt" {
		t.Errorf("merge changes = %+v, want only what topic brought", changes)
	}
}

// TestChangesCancelled checks a done ctx stops Changes before it starts.
func TestChangesCancelled(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Changes(ctx, "HEAD"); !errors.Is(err, context.Canceled) {
		t.Errorf("Changes with a done ctx: %v, want context.Canceled", err)
	}
	if _, err := r.Changes(context.Background(), "nope"); !errors.Is(err, ErrResolve) {
		t.Errorf("Changes(nope): %v, want ErrResolve", err)
	}
}

// diffOf diffs the change to path in HEAD.
func diffOf(t *testing.T, r *Repository, path string, maxSize int64) FileDiff {
	t.Helper()
	changes, err := r.Changes(context.Background(), "HEAD")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	d, err := r.FileDiff(context.Background(), changeOf(t, changes, path), maxSize)
	if err != nil {
		t.Fatalf("FileDiff(%s): %v", path, err)
	}
	return d
}

// hunkText is a hunk as a unified diff would show it.
func hunkText(h Hunk) string {
	out := []string{fmt.Sprintf("@@ -%d,%d +%d,%d @@", h.OldStart+1, h.OldCount, h.NewStart+1, h.NewCount)}
	for _, l := range h.Lines {
		out = append(out, map[DiffOp]string{DiffContext: " ", DiffAdd: "+", DiffDelete: "-"}[l.Op]+l.Text)
	}
	return strings.Join(out, "\n")
}

// TestFileDiff checks an edited file's hunks: the changed lines with three
// lines around them, as git shows them.
func TestFileDiff(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	d := diffOf(t, r, "poem.txt", 0)
	if d.Added != 2 || d.Deleted != 2 || len(d.Hunks) != 2 {
		t.Fatalf("diff = +%d -%d in %d hunks, want +2 -2 in 2", d.Added, d.Deleted, len(d.Hunks))
	}
	want := "@@ -7,7 +7,7 @@\n line 7\n line 8\n line 9\n-line 10\n+line 10 edited\n line 11\n line 12\n line 13"
	if got := hunkText(d.Hunks[0]); got != want {
		t.Errorf("first hunk:\n%s\nwant:\n%s", got, want)
	}
	if h := d.Hunks[1]; h.OldStart != 21 || h.NewStart != 21 || h.OldCount != 7 {
		t.Errorf("second hunk at -%d,%d +%d, want -22,7 +22", h.OldStart+1, h.OldCount, h.NewStart+1)
	}

	added := diffOf(t, r, "added.txt", 0)
	if len(added.Hunks) != 1 || hunkText(added.Hunks[0]) != "@@ -1,0 +1,1 @@\n+new here" {
		t.Errorf("added file: %+v", added.Hunks)
	}
	if gone := diffOf(t, r, "gone.txt", 0); gone.Deleted != 1 || gone.Added != 0 {
		t.Errorf("deleted file: +%d -%d, want -1", gone.Added, gone.Deleted)
	}
	if moved := diffOf(t, r, "new/name.txt", 0); len(moved.Hunks) != 0 {
		t.Errorf("pure rename has hunks: %+v", moved.Hunks)
	}
}

// TestFileDiffKinds checks binary files, files over the limit and submodules.
func TestFileDiffKinds(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	if d := diffOf(t, r, "image.bin", 0); !d.Binary || len(d.Hunks) != 0 {
		t.Errorf("binary: %+v", d)
	}
	if d := diffOf(t, r, "poem.txt", 10); !d.TooLarge || len(d.Hunks) != 0 {
		t.Errorf("over the limit: %+v", d)
	}
	sub := diffOf(t, r, "vendor/lib", 0)
	want := "@@ -1,1 +1,1 @@\n-Subproject commit " + git_util.ChangeKindsSubmoduleBefore + "\n+Subproject commit " + git_util.ChangeKindsSubmoduleAfter
	if len(sub.Hunks) != 1 || hunkText(sub.Hunks[0]) != want {
		t.Errorf("submodule: %+v", sub.Hunks)
	}
}

// TestFileDiffCachedAndCancelled checks a diff is computed once, and a done
// ctx stops one not yet cached.
func TestFileDiffCachedAndCancelled(t *testing.T) {
	r := openBuilt(t, git_util.ChangeKinds)
	changes, err := r.Changes(context.Background(), "HEAD")
	if err != nil {
		t.Fatalf("Changes: %v", err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	poem := changeOf(t, changes, "poem.txt")
	if _, err := r.FileDiff(ctx, poem, 0); !errors.Is(err, context.Canceled) {
		t.Errorf("FileDiff with a done ctx: %v, want context.Canceled", err)
	}
	first, _ := r.FileDiff(context.Background(), poem, 0)
	again, err := r.FileDiff(ctx, poem, 0) // cached: the done ctx does not matter
	if err != nil || &again.Hunks[0] != &first.Hunks[0] {
		t.Errorf("second FileDiff = %v; want the cached diff", err)
	}
	// What was diffed without a limit is not what is diffed with one.
	if d, err := r.FileDiff(context.Background(), poem, 1); err != nil || !d.TooLarge {
		t.Errorf("FileDiff limited to a byte = %+v, %v; want it TooLarge", d, err)
	}
	if d, _ := r.FileDiff(context.Background(), poem, 0); d.TooLarge {
		t.Error("the TooLarge diff was kept for the unlimited one")
	}
}

// TestHunksMerge checks changes closer than twice the context share a hunk,
// and farther ones do not.
func TestHunksMerge(t *testing.T) {
	lines := func(n int) string { return strings.Repeat("same\n", n) }
	for _, c := range []struct {
		gap, hunks int
	}{{2 * diffContext, 1}, {2*diffContext + 1, 2}} {
		d := hunksOf([]diffmatchpatch.Diff{
			{Type: diffmatchpatch.DiffEqual, Text: lines(10)},
			{Type: diffmatchpatch.DiffDelete, Text: "a\n"},
			{Type: diffmatchpatch.DiffEqual, Text: lines(c.gap)},
			{Type: diffmatchpatch.DiffInsert, Text: "b\n"},
			{Type: diffmatchpatch.DiffEqual, Text: lines(10)},
		})
		if len(d.Hunks) != c.hunks {
			t.Errorf("gap %d: %d hunks, want %d", c.gap, len(d.Hunks), c.hunks)
		}
		if h := d.Hunks[0]; h.OldStart != 10-diffContext || len(h.Lines) == 0 || h.Lines[0].Text != "same" {
			t.Errorf("gap %d: first hunk starts at %d, want %d", c.gap, h.OldStart, 10-diffContext)
		}
	}
	if d := hunksOf([]diffmatchpatch.Diff{{Type: diffmatchpatch.DiffEqual, Text: "x\ny"}}); len(d.Hunks) != 0 {
		t.Errorf("unchanged text has hunks: %+v", d.Hunks)
	}
}

// pathsOf is each change as its status letter and path.
func pathsOf(changes []Change) string {
	var out []string
	for _, c := range changes {
		out = append(out, c.Status.Letter()+" "+c.Path())
	}
	return strings.Join(out, ", ")
}

// mainLine is the full name of Branched's main line: the branch that is not
// the feature.
func mainLine(t *testing.T, r *Repository) string {
	t.Helper()
	branches, err := r.Branches(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for _, b := range branches {
		if b.Name != "feature/widget" {
			return b.Full
		}
	}
	t.Fatal("no main line")
	return ""
}

// TestCompare checks two branches are compared from their merge base with
// three dots, and directly with two.
func TestCompare(t *testing.T) {
	r := openBuilt(t, git_util.Branched)
	main := mainLine(t, r)
	ctx := context.Background()

	three, err := r.Compare(ctx, main, "feature/widget", true)
	if err != nil {
		t.Fatalf("Compare three dots: %v", err)
	}
	if got := pathsOf(three.Changes); got != "A widget.txt" {
		t.Errorf("three dots: %s, want only what the feature added", got)
	}
	if !three.MergeBase || three.Linear || three.Unrelated || subjectOf(t, r, three.Base) != "base commit" {
		t.Errorf("three dots = %+v, want from the merge base", three)
	}

	two, err := r.Compare(ctx, main, "feature/widget", false)
	if err != nil {
		t.Fatalf("Compare two dots: %v", err)
	}
	if got := pathsOf(two.Changes); got != "M app.txt, A widget.txt" {
		t.Errorf("two dots: %s, want main's advance undone too", got)
	}
	if two.MergeBase || subjectOf(t, r, two.Base) != "advance main" {
		t.Errorf("two dots = %+v, want from main", two)
	}

	// From an ancestor both ways are the same.
	linear, err := r.Compare(ctx, "feature/widget~1", "feature/widget", true)
	if err != nil || !linear.Linear || pathsOf(linear.Changes) != "A widget.txt" {
		t.Errorf("from an ancestor = %+v, %v; want Linear", linear, err)
	}
	if _, err := r.Compare(ctx, "nope", "HEAD", true); !errors.Is(err, ErrResolve) {
		t.Errorf("Compare(nope): %v, want ErrResolve", err)
	}
}

// TestCompareUnrelated checks commits sharing no history are compared
// directly even when asked for three dots.
func TestCompareUnrelated(t *testing.T) {
	r := openBuilt(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		b := git_util.Branched(fs, rel)
		if b.Err() != nil {
			return b
		}
		// An orphan commit holding the main line's tree.
		gr := b.Repository()
		tip, err := gr.ResolveRevision("feature/widget~1")
		if err != nil {
			t.Fatal(err)
		}
		mainTip, err := gr.CommitObject(*tip)
		if err != nil {
			t.Fatal(err)
		}
		orphan := &object.Commit{Author: mainTip.Author, Committer: mainTip.Committer, Message: "orphan", TreeHash: mainTip.TreeHash}
		obj := gr.Storer.NewEncodedObject()
		if err := orphan.Encode(obj); err != nil {
			t.Fatal(err)
		}
		h, err := gr.Storer.SetEncodedObject(obj)
		if err != nil {
			t.Fatal(err)
		}
		if err := gr.Storer.SetReference(plumbing.NewHashReference("refs/heads/orphan", h)); err != nil {
			t.Fatal(err)
		}
		return b
	})
	c, err := r.Compare(context.Background(), "orphan", "feature/widget", true)
	if err != nil {
		t.Fatalf("Compare: %v", err)
	}
	if !c.Unrelated || c.MergeBase || pathsOf(c.Changes) != "A widget.txt" {
		t.Errorf("unrelated = %+v, want compared directly", c)
	}
}

// TestCompareCancelled checks a done ctx stops a comparison not yet cached.
func TestCompareCancelled(t *testing.T) {
	r := openBuilt(t, git_util.Branched)
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	if _, err := r.Compare(ctx, "feature/widget~1", "feature/widget", true); !errors.Is(err, context.Canceled) {
		t.Errorf("Compare with a done ctx: %v, want context.Canceled", err)
	}
}

// TestRenamesBounded checks renames are found by content while what was
// added and deleted is small enough to read, and past that only those
// whose content is the same.
func TestRenamesBounded(t *testing.T) {
	var text, edited strings.Builder
	for i := range 40 {
		fmt.Fprintf(&text, "line %d\n", i)
		if i == 20 {
			edited.WriteString("line 20 edited\n")
			continue
		}
		fmt.Fprintf(&edited, "line %d\n", i)
	}
	r := openBuilt(t, func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).
			Write("edited.txt", text.String()).
			Write("same.txt", "the same, moved\n").
			Commit("write").
			Remove("edited.txt").
			Write("renamed.txt", edited.String()).
			Move("same.txt", "moved.txt").
			Commit("move")
	})
	list := func() string {
		r.compares = newLRU[Comparison](comparesCacheSize)
		changes, err := r.Changes(t.Context(), "HEAD")
		if err != nil {
			t.Fatal(err)
		}
		var got []string
		for _, c := range changes {
			got = append(got, c.Status.Letter()+" "+c.From+" -> "+c.To)
		}
		return strings.Join(got, ", ")
	}
	if got, want := list(), "R same.txt -> moved.txt, R edited.txt -> renamed.txt"; got != want {
		t.Errorf("small: %s, want %s", got, want)
	}
	old := renameBytes
	renameBytes = 100
	t.Cleanup(func() { renameBytes = old })
	if got, want := list(), "D edited.txt -> , R same.txt -> moved.txt, A  -> renamed.txt"; got != want {
		t.Errorf("past renameBytes: %s, want %s", got, want)
	}
}
