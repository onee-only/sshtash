// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package relpath is how sshtash writes a path within something: a
// repository's in the filesystem that holds them, a file's in a tree, a
// name a client gives. Each is slash-separated, and read the same way.
package relpath

import (
	"path"
	"strings"
)

// Clean is p within its top: cleaned, so that no ".." leaves it, without a
// leading or a trailing "/", and "" for the top itself. Every way of
// writing the same path is cleaned to the same.
func Clean(p string) string {
	return strings.TrimPrefix(path.Clean("/"+p), "/")
}
