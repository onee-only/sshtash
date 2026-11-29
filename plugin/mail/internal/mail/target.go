// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mail

import (
	"context"
	"errors"
	"fmt"
	"path"
	"slices"
	"strings"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/patch"
)

// baseWalk is how far back a branch's history is looked through for a
// series' base-commit.
const baseWalk = 2000

// maxFile is how large a file a series is applied to may be.
const maxFile = 8 << 20

// target is the branch a series is shown against, and why.
type target struct {
	Branch plugin.Ref
	Why    string
	// Behind is how many commits the branch has had since the series'
	// base, -1 if that is not known.
	Behind int
}

// chooseTarget is the branch the version v is for: the one its prefix
// names ([PATCH feature/x]); else the one its base-commit is on, the
// default branch first; else the default branch.
func chooseTarget(ctx context.Context, r plugin.Reader, v api.Version) (target, []plugin.Ref, error) {
	branches, err := r.Branches(ctx)
	if err != nil {
		return target{}, nil, err
	}
	if len(branches) == 0 {
		return target{}, nil, errors.New("the repository has no branches")
	}
	for _, tag := range v.Tags {
		if i := slices.IndexFunc(branches, func(b plugin.Ref) bool { return b.Name == tag }); i >= 0 {
			t := target{Branch: branches[i], Why: "its subject names it", Behind: -1}
			t.Behind = behind(ctx, r, t.Branch, v.Base)
			return t, branches, nil
		}
	}
	order := slices.Clone(branches)
	if head, err := r.HeadRef(ctx); err == nil {
		if i := slices.IndexFunc(order, func(b plugin.Ref) bool { return b.Full == head.Full }); i > 0 {
			order[0], order[i] = order[i], order[0]
		}
	}
	if v.Base != "" {
		for _, b := range order {
			if n := behind(ctx, r, b, v.Base); n >= 0 {
				return target{Branch: b, Why: "its base-commit is on it", Behind: n}, branches, nil
			}
		}
	}
	return target{Branch: order[0], Why: "the default branch", Behind: behind(ctx, r, order[0], v.Base)}, branches, nil
}

// behind is how many commits b has had since base, -1 if base is not
// among the last baseWalk of its history.
func behind(ctx context.Context, r plugin.Reader, b plugin.Ref, base string) int {
	if base == "" {
		return -1
	}
	it, err := r.Log(ctx, b.Hash)
	if err != nil {
		return -1
	}
	seen := 0
	for seen < baseWalk {
		commits, err := it.Next(ctx, 200)
		if err != nil {
			return -1
		}
		for _, c := range commits {
			if strings.HasPrefix(c.Hash, base) || strings.HasPrefix(base, c.Hash) {
				return seen
			}
			seen++
		}
		if len(commits) < 200 {
			break
		}
	}
	return -1
}

// treeSource is the tree of a commit, for a series to apply to.
type treeSource struct {
	r    plugin.Reader
	rev  string
	dirs map[string][]plugin.TreeEntry
}

func newTreeSource(r plugin.Reader, rev string) *treeSource {
	return &treeSource{r: r, rev: rev, dirs: map[string][]plugin.TreeEntry{}}
}

var _ patch.Source = (*treeSource)(nil)

func (s *treeSource) File(ctx context.Context, p string) ([]byte, bool, error) {
	dir := path.Dir(p)
	if dir == "." {
		dir = ""
	}
	entries, ok := s.dirs[dir]
	if !ok {
		var err error
		entries, err = s.r.Tree(ctx, s.rev, dir)
		switch {
		case errors.Is(err, plugin.ErrPathNotFound):
			entries = nil
		case err != nil:
			return nil, false, err
		}
		s.dirs[dir] = entries
	}
	i := slices.IndexFunc(entries, func(e plugin.TreeEntry) bool { return e.Name == path.Base(p) })
	if i < 0 {
		return nil, false, nil
	}
	switch e := entries[i]; e.Kind {
	case plugin.EntryDir:
		return nil, false, fmt.Errorf("%s is a directory", p)
	case plugin.EntrySubmodule:
		return nil, false, fmt.Errorf("%s is a submodule", p)
	default:
		data, err := s.r.Blob(ctx, e.Hash, maxFile)
		if errors.Is(err, plugin.ErrTooLarge) {
			return nil, false, fmt.Errorf("%s is too large to apply to", p)
		}
		return data, err == nil, err
	}
}
