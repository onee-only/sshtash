// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package patch_test

import (
	"context"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/plugin/mail/internal/patch"
)

// tree is a Source of the test's.
type tree map[string]string

func (t tree) File(_ context.Context, path string) ([]byte, bool, error) {
	s, ok := t[path]
	return []byte(s), ok, nil
}

// numbered is eight lines, "line a" to "line h".
func numbered() string {
	var b strings.Builder
	for i := 1; i <= 8; i++ {
		b.WriteString("line " + string(rune('a'+i-1)) + "\n")
	}
	return b.String()
}

const change = `diff --git a/f.txt b/f.txt
index 1111111..2222222 100644
--- a/f.txt
+++ b/f.txt
@@ -4,3 +4,3 @@
 line d
-line e
+line E
 line f
`

func TestApplyInPlace(t *testing.T) {
	res := patch.Apply(t.Context(), tree{"f.txt": numbered()}, []patch.Patch{{Index: 1, Diff: change}})
	if res.Failure != nil {
		t.Fatal(res.Failure)
	}
	if len(res.Files) != 1 || res.Files[0].Status != patch.Modified || res.Moved != 0 {
		t.Fatalf("%+v", res)
	}
	if got := string(res.Files[0].New); got != strings.Replace(numbered(), "line e", "line E", 1) {
		t.Errorf("%q", got)
	}
}

// TestApplyMoved checks a hunk is found where the file has moved it.
func TestApplyMoved(t *testing.T) {
	res := patch.Apply(t.Context(), tree{"f.txt": "new 1\nnew 2\n" + numbered()}, []patch.Patch{{Index: 1, Diff: change}})
	if res.Failure != nil {
		t.Fatal(res.Failure)
	}
	if res.Moved != 1 || !strings.Contains(string(res.Files[0].New), "new 2\nline a\nline b\nline c\nline d\nline E\n") {
		t.Errorf("moved %d: %q", res.Moved, res.Files[0].New)
	}
}

// TestApplyFails checks a hunk whose lines are not there is reported with
// the lines where it was looked for.
func TestApplyFails(t *testing.T) {
	res := patch.Apply(t.Context(), tree{"f.txt": strings.Replace(numbered(), "line e", "line X", 1)},
		[]patch.Patch{{Index: 2, Title: "it", Diff: change}})
	f := res.Failure
	if f == nil || f.Patch != 2 || f.Path != "f.txt" || f.Hunk != 1 || len(f.Want) != 3 || f.NearStart != 1 {
		t.Fatalf("%+v", f)
	}
	if !strings.Contains(strings.Join(f.Near, ""), "line X") || !strings.Contains(f.Error(), "patch 2 f.txt: hunk 1 (@@ -4,3 +4,3 @@)") {
		t.Errorf("%v %q", f, f.Near)
	}
	if res := patch.Apply(t.Context(), tree{}, []patch.Patch{{Index: 1, Diff: change}}); res.Failure == nil || res.Failure.Reason != "it is not there" {
		t.Errorf("a file not there: %+v", res.Failure)
	}
}

// TestApplySeries checks a series applies each patch over the one before,
// new files, deletions and renames among them, and CRLF files keep their
// endings.
func TestApplySeries(t *testing.T) {
	create := `diff --git a/new.txt b/new.txt
new file mode 100644
index 0000000..1111111
--- /dev/null
+++ b/new.txt
@@ -0,0 +1,2 @@
+hello
+world
`
	edit := `diff --git a/new.txt b/new.txt
index 1111111..2222222 100644
--- a/new.txt
+++ b/new.txt
@@ -1,2 +1,2 @@
-hello
+goodbye
 world
diff --git a/old.txt b/gone.txt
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
diff --git a/crlf.txt b/crlf.txt
index 4444444..5555555 100644
--- a/crlf.txt
+++ b/crlf.txt
@@ -1,2 +1,2 @@
 one
-two
+TWO
`
	src := tree{"old.txt": "old\n", "a.txt": "same\n", "crlf.txt": "one\r\ntwo\r\n"}
	res := patch.Apply(t.Context(), src, []patch.Patch{{Index: 1, Diff: create}, {Index: 2, Diff: edit}})
	if res.Failure != nil {
		t.Fatal(res.Failure)
	}
	got := map[string]patch.File{}
	for _, f := range res.Files {
		got[f.Path] = f
	}
	if f := got["new.txt"]; f.Status != patch.Added || string(f.New) != "goodbye\nworld\n" {
		t.Errorf("new.txt %+v", f)
	}
	if f := got["old.txt"]; f.Status != patch.Deleted {
		t.Errorf("old.txt %+v", f)
	}
	if f := got["b.txt"]; f.Status != patch.Renamed || f.From != "a.txt" || string(f.New) != "same\n" {
		t.Errorf("b.txt %+v", f)
	}
	if f := got["crlf.txt"]; string(f.New) != "one\r\nTWO\r\n" {
		t.Errorf("crlf.txt %q", f.New)
	}
	if len(res.Files) != 4 {
		t.Errorf("files %+v", res.Files)
	}
	// Created twice: there already.
	if res := patch.Apply(t.Context(), tree{"new.txt": "x\n"}, []patch.Patch{{Index: 1, Diff: create}}); res.Failure == nil {
		t.Error("created over a file")
	}
}
