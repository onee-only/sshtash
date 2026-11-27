// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"errors"
	"fmt"
	"os"

	"github.com/go-git/go-billy/v6"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/storage/filesystem"
)

// DefaultBranch is the branch HEAD names in a repository Init creates.
const DefaultBranch = "main"

// ErrExists is returned by Init when something is already at its path.
var ErrExists = errors.New("git: path already exists")

// Init creates an empty bare repository at the billy-relative path rel
// inside fsys, whose HEAD names DefaultBranch. Nothing may be at rel yet
// (else ErrExists), so Init never takes over an existing directory.
func Init(fsys billy.Filesystem, rel string) error {
	if _, err := fsys.Lstat(rel); err == nil {
		return fmt.Errorf("%w: %s", ErrExists, rel)
	} else if !errors.Is(err, os.ErrNotExist) {
		return fmt.Errorf("git: init %s: %w", rel, err)
	}
	if err := fsys.MkdirAll(rel, 0o755); err != nil {
		return fmt.Errorf("git: init %s: %w", rel, err)
	}
	dir, err := fsys.Chroot(rel)
	if err != nil {
		return fmt.Errorf("git: init %s: %w", rel, err)
	}
	storer := filesystem.NewStorage(dir, cache.NewObjectLRUDefault())
	if _, err := gogit.Init(storer, gogit.WithDefaultBranch(plumbing.NewBranchReferenceName(DefaultBranch))); err != nil {
		return fmt.Errorf("git: init %s: %w", rel, err)
	}
	return nil
}
