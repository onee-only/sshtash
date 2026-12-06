// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata

import (
	"errors"
	"fmt"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/onee-only/sshtash/internal/utils/relpath"
)

// ErrInvalid is returned, wrapped with what is wrong, for a name or a
// description the catalog does not take.
var ErrInvalid = errors.New("metadata: invalid repository")

const (
	// MaxNameLength caps a name, in bytes.
	MaxNameLength = 100
	// MaxDescriptionLength caps a description, in characters.
	MaxDescriptionLength = 300
)

// FoldName is the key of a repository's name in any case, as sshtash finds
// a repository by its name: names that differ in case alone share it.
func FoldName(name string) string { return strings.ToLower(name) }

// NameOf is the name a client's repository argument stands for:
// "/project.git", "project.git" and "project" all name "project", the
// suffix in any case, as the name is. Dot segments are resolved within the
// argument, so none can escape it; it is looked up in the catalog, not on
// a filesystem, either way.
func NameOf(arg string) string {
	name := relpath.Clean(arg)
	if n := len(name) - len(".git"); n >= 0 && strings.EqualFold(name[n:], ".git") {
		name = name[:n]
	}
	return name
}

// ValidateName reports whether name can name a repository: letters,
// digits, ".", "_" and "-", starting with a letter, a digit or "_", and not
// ending in ".git". So a name is the path of its clone address as written,
// which reads back as the same name: one part, nothing that path.Clean
// would change, and no ".git" that the address's own suffix could be
// mistaken for. Nor does it start with "git-", in any case: an SSH command
// that does is a git command's, so a repository named so could not be
// opened by its name. (That two names differ in case alone is the
// catalog's to refuse: see Store.Create.)
func ValidateName(name string) error {
	switch {
	case name == "":
		return fmt.Errorf("%w: a name is required", ErrInvalid)
	case len(name) > MaxNameLength:
		return fmt.Errorf("%w: a name is at most %d characters", ErrInvalid, MaxNameLength)
	}
	for i, c := range name {
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z', c >= '0' && c <= '9', c == '_':
		case c == '.' || c == '-':
			if i == 0 {
				return fmt.Errorf("%w: a name does not start with %q", ErrInvalid, c)
			}
		default:
			return fmt.Errorf("%w: a name is letters, digits, '.', '_' and '-', not %q", ErrInvalid, c)
		}
	}
	lower := strings.ToLower(name)
	if strings.HasSuffix(lower, ".git") {
		return fmt.Errorf("%w: a name does not end in .git", ErrInvalid)
	}
	if strings.HasPrefix(lower, "git-") {
		return fmt.Errorf("%w: a name does not start with git-", ErrInvalid)
	}
	return nil
}

// ValidateDescription reports whether desc can describe a repository: one
// line of printable characters, at most MaxDescriptionLength of them.
func ValidateDescription(desc string) error {
	if !utf8.ValidString(desc) {
		return fmt.Errorf("%w: a description is UTF-8 text", ErrInvalid)
	}
	if utf8.RuneCountInString(desc) > MaxDescriptionLength {
		return fmt.Errorf("%w: a description is at most %d characters", ErrInvalid, MaxDescriptionLength)
	}
	if strings.ContainsFunc(desc, func(c rune) bool { return !unicode.IsPrint(c) }) {
		return fmt.Errorf("%w: a description is one line of printable characters", ErrInvalid)
	}
	return nil
}
