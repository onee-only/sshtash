// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package patch_test

import (
	"reflect"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/patch"
)

const create = `diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+hello
+world
`

const edit = `diff --git a/new.txt b/new.txt
index 1111111..2222222 100644
--- a/new.txt
+++ b/new.txt
@@ -4,3 +4,3 @@
 line d
-line e
+line E
 line f
diff --git a/old.txt b/old.txt
deleted file mode 100644
index 3333333..0000000
--- a/old.txt
+++ /dev/null
@@ -1 +0,0 @@
-old
diff --git a/a.txt b/b.txt
similarity index 100%
rename from a.txt
rename to b.txt
diff --git a/img.png b/img.png
index 6666666..7777777 100644
Binary files a/img.png and b/img.png differ
`

// TestFiles checks the files of a series are each patch's, in order, as
// sent: their hunks where the diff says, from 0, whatever is in any tree.
func TestFiles(t *testing.T) {
	files, err := patch.Files([]patch.Patch{{Index: 1, Diff: create}, {Index: 2, Diff: "  \n"}, {Index: 3, Diff: edit}})
	if err != nil {
		t.Fatal(err)
	}
	want := []ext.DiffFile{
		{Path: "new.txt", Status: ext.ChangeAdded, Hunks: []ext.DiffHunk{{
			OldStart: 0, OldCount: 0, NewStart: 0, NewCount: 2,
			Lines: []ext.DiffLine{{Op: ext.DiffAdd, Text: "hello"}, {Op: ext.DiffAdd, Text: "world"}},
		}}},
		{Path: "new.txt", Status: ext.ChangeModified, Hunks: []ext.DiffHunk{{
			OldStart: 3, OldCount: 3, NewStart: 3, NewCount: 3,
			Lines: []ext.DiffLine{
				{Op: ext.DiffContext, Text: "line d"}, {Op: ext.DiffDelete, Text: "line e"},
				{Op: ext.DiffAdd, Text: "line E"}, {Op: ext.DiffContext, Text: "line f"},
			},
		}}},
		{Path: "old.txt", Status: ext.ChangeDeleted, Hunks: []ext.DiffHunk{{
			OldStart: 0, OldCount: 1, NewStart: 0, NewCount: 0,
			Lines: []ext.DiffLine{{Op: ext.DiffDelete, Text: "old"}},
		}}},
		{Path: "b.txt", From: "a.txt", Status: ext.ChangeRenamed, Hunks: []ext.DiffHunk{}},
		{Path: "img.png", Status: ext.ChangeModified, Binary: true},
	}
	if !reflect.DeepEqual(files, want) {
		t.Errorf("Files =\n%+v\nwant\n%+v", files, want)
	}
}

// TestFilesUnread checks a diff that cannot be read is an error naming its
// patch.
func TestFilesUnread(t *testing.T) {
	bad := "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -1,2 +1,2 @@\n-only one line\n"
	if _, err := patch.Files([]patch.Patch{{Index: 4, Diff: bad}}); err == nil || !strings.Contains(err.Error(), "patch 4") {
		t.Errorf("Files = %v, want patch 4's error", err)
	}
}

// TestFilesFromLineZero checks a hunk a diff says starts at line 0, before
// the first, though it has lines, starts at the first.
func TestFilesFromLineZero(t *testing.T) {
	files, err := patch.Files([]patch.Patch{{Index: 1, Diff: "diff --git a/f b/f\n--- a/f\n+++ b/f\n@@ -0 +0 @@\n-a\n+b\n"}})
	if err != nil {
		t.Fatal(err)
	}
	if len(files) != 1 || len(files[0].Hunks) != 1 {
		t.Fatalf("Files = %+v", files)
	}
	if h := files[0].Hunks[0]; h.OldStart != 0 || h.NewStart != 0 {
		t.Errorf("the hunk starts at -%d +%d, want the first line", h.OldStart, h.NewStart)
	}
}
