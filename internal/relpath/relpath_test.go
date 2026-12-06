// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package relpath

import "testing"

func TestClean(t *testing.T) {
	for p, want := range map[string]string{
		"": "", ".": "", "/": "", "..": "", "../..": "", "//": "",
		"a": "a", "/a/b/": "a/b", "a//b": "a/b", "./a/./b": "a/b",
		"a/../b": "b", "../a": "a", "/../../etc/passwd": "etc/passwd", "a/b/..": "a",
	} {
		if got := Clean(p); got != want {
			t.Errorf("Clean(%q) = %q, want %q", p, got, want)
		}
	}
}
