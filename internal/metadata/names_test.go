// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"errors"
	"path"
	"strings"
	"testing"
)

func TestValidateName(t *testing.T) {
	valid := []string{"a", "project", "my-repo", "my_repo", "v1.2", "_private", "A9", "x.github", "a.git.b", "git", "gitx", "my-git-", strings.Repeat("a", MaxNameLength)}
	for _, name := range valid {
		if err := ValidateName(name); err != nil {
			t.Errorf("ValidateName(%q) = %v, want nil", name, err)
		}
		// The server reads a name back from its clone address this way.
		if back := strings.TrimSuffix(strings.TrimPrefix(path.Clean("/"+name+".git"), "/"), ".git"); back != name {
			t.Errorf("%q reads back from its address as %q", name, back)
		}
	}
	invalid := []string{
		"", "/a", "a/", "team/project", "a/b/c", ".", "..", "a/../b", ".hidden", "-flag",
		"a.git", "a.GIT", "with space", "tab\tname", "new\nline", "a\\b", "é", "a:b", "a~b", "git-foo", "GIT-foo", "Git-",
		strings.Repeat("a", MaxNameLength+1),
	}
	for _, name := range invalid {
		if err := ValidateName(name); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateName(%q) = %v, want ErrInvalid", name, err)
		}
	}
}

func TestValidateDescription(t *testing.T) {
	for _, desc := range []string{"", "A small tool.", "한국어 설명", strings.Repeat("é", MaxDescriptionLength)} {
		if err := ValidateDescription(desc); err != nil {
			t.Errorf("ValidateDescription(%q) = %v, want nil", desc, err)
		}
	}
	for _, desc := range []string{"two\nlines", "a\ttab", "\x1b[31mred", "bad \xff utf-8", strings.Repeat("é", MaxDescriptionLength+1)} {
		if err := ValidateDescription(desc); !errors.Is(err, ErrInvalid) {
			t.Errorf("ValidateDescription(%q) = %v, want ErrInvalid", desc, err)
		}
	}
}
