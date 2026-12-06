// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package relpath

import (
	"strings"
	"testing"
)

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

// FuzzClean checks a path a client gives is cleaned to one within its top,
// whatever it says, and that cleaning it again changes nothing.
func FuzzClean(f *testing.F) {
	for _, s := range []string{"", "/../../etc/passwd", "a//b/./..", "...", "a/.../b", "\\..\\x"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, p string) {
		c := Clean(p)
		if Clean(c) != c {
			t.Errorf("Clean(%q) = %q, which cleans to %q", p, c, Clean(c))
		}
		if c == "" {
			return
		}
		for seg := range strings.SplitSeq(c, "/") {
			if seg == "" || seg == "." || seg == ".." {
				t.Errorf("Clean(%q) = %q, with a segment %q", p, c, seg)
			}
		}
	})
}
