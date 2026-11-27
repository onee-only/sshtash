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
