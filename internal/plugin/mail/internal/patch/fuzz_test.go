// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package patch_test

import (
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/patch"
)

// FuzzFiles checks a diff anyone may mail is read, or refused, and that
// what is read is a diff to show: each hunk within its file, as many lines
// on each side as it says.
func FuzzFiles(f *testing.F) {
	for _, s := range []string{create, edit, "@@ -0,1 +1 @@\n-x\n", "diff --git a/x b/x\n--- a/x\n+++ b/x\n@@ -1 +1 @@\n-a\n+b\n"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, diff string) {
		files, err := patch.Files([]patch.Patch{{Index: 1, Diff: diff}})
		if err != nil {
			return
		}
		for _, file := range files {
			for _, h := range file.Hunks {
				if h.OldStart < 0 || h.NewStart < 0 || h.OldCount < 0 || h.NewCount < 0 {
					t.Fatalf("%s: hunk %+v starts or counts below 0", file.Path, h)
				}
				var old, new int
				for _, l := range h.Lines {
					if l.Op != ext.DiffAdd {
						old++
					}
					if l.Op != ext.DiffDelete {
						new++
					}
				}
				if old != h.OldCount || new != h.NewCount {
					t.Fatalf("%s: hunk says -%d +%d, has -%d +%d", file.Path, h.OldCount, h.NewCount, old, new)
				}
			}
		}
	})
}
