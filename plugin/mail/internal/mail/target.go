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
	"sync"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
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
	Branch pluginapi.Ref
	Why    string
	// Behind is how many commits the branch has had since the series'
	// base, -1 if that is not known.
	Behind int
}

// chooseTarget is the branch the version v is for: the one its prefix
// names ([PATCH feature/x]); else the one its base-commit is on, the
// default branch first; else the default branch. behind is how many
// commits a branch has had since v's base, -1 if that is not known.
func chooseTarget(ctx context.Context, r pluginapi.Reader, v api.Version, behind func(pluginapi.Ref) int) (target, []pluginapi.Ref, error) {
	branches, err := r.Branches(ctx)
	if err != nil {
		return target{}, nil, err
	}
	if len(branches) == 0 {
		return target{}, nil, errors.New("the repository has no branches")
	}
	for _, tag := range v.Tags {
		if i := slices.IndexFunc(branches, func(b pluginapi.Ref) bool { return b.Name == tag }); i >= 0 {
			t := target{Branch: branches[i], Why: "its subject names it", Behind: -1}
			t.Behind = behind(t.Branch)
			return t, branches, nil
		}
	}
	order := slices.Clone(branches)
	if head, err := r.HeadRef(ctx); err == nil {
		if i := slices.IndexFunc(order, func(b pluginapi.Ref) bool { return b.Full == head.Full }); i > 0 {
			order[0], order[i] = order[i], order[0]
		}
	}
	if v.Base != "" {
		for _, b := range order {
			if n := behind(b); n >= 0 {
				return target{Branch: b, Why: "its base-commit is on it", Behind: n}, branches, nil
			}
		}
	}
	return target{Branch: order[0], Why: "the default branch", Behind: behind(order[0])}, branches, nil
}

// maxBehinds is how many distances a behinds keeps, at most: past it, it
// starts afresh.
const maxBehinds = 4096

// behinds keeps how many commits each branch tip is past a base-commit: a
// commit's history does not change, so what is walked once is not walked
// again, as a series' versions and targets are shown in turn.
type behinds struct {
	mu   sync.Mutex
	dist map[behindKey]int
}

type behindKey struct {
	repo      pluginapi.RepoID
	tip, base string
}

// of is how many commits b, of the repository repo read with r, has had
// since base, -1 if base is not among the last baseWalk of its history,
// or that could not be read.
func (c *behinds) of(ctx context.Context, repo pluginapi.RepoID, r pluginapi.Reader, b pluginapi.Ref, base string) int {
	if base == "" {
		return -1
	}
	k := behindKey{repo: repo, tip: b.Hash, base: base}
	c.mu.Lock()
	n, ok := c.dist[k]
	c.mu.Unlock()
	if ok {
		return n
	}
	n, err := walkBehind(ctx, r, b.Hash, base)
	if err != nil {
		return -1 // not kept: it may be read the next time
	}
	c.mu.Lock()
	if c.dist == nil || len(c.dist) >= maxBehinds {
		c.dist = map[behindKey]int{}
	}
	c.dist[k] = n
	c.mu.Unlock()
	return n
}

// walkBehind is how many commits the history of tip has before base, -1
// if base is not among its last baseWalk.
func walkBehind(ctx context.Context, r pluginapi.Reader, tip, base string) (int, error) {
	it, err := r.Log(ctx, tip)
	if err != nil {
		return 0, err
	}
	seen := 0
	for seen < baseWalk {
		commits, err := it.Next(ctx, 200)
		if err != nil {
			return 0, err
		}
		for _, c := range commits {
			if strings.HasPrefix(c.Hash, base) || strings.HasPrefix(base, c.Hash) {
				return seen, nil
			}
			seen++
		}
		if len(commits) < 200 {
			break
		}
	}
	return -1, nil
}

// treeSource is the tree of a commit, for a series to apply to.
type treeSource struct {
	r    pluginapi.Reader
	rev  string
	dirs map[string][]pluginapi.TreeEntry
}

func newTreeSource(r pluginapi.Reader, rev string) *treeSource {
	return &treeSource{r: r, rev: rev, dirs: map[string][]pluginapi.TreeEntry{}}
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
		case errors.Is(err, pluginapi.ErrPathNotFound):
			entries = nil
		case err != nil:
			return nil, false, err
		}
		s.dirs[dir] = entries
	}
	i := slices.IndexFunc(entries, func(e pluginapi.TreeEntry) bool { return e.Name == path.Base(p) })
	if i < 0 {
		return nil, false, nil
	}
	switch e := entries[i]; e.Kind {
	case pluginapi.EntryDir:
		return nil, false, fmt.Errorf("%s is a directory", p)
	case pluginapi.EntrySubmodule:
		return nil, false, fmt.Errorf("%s is a submodule", p)
	default:
		data, err := s.r.Blob(ctx, e.Hash, maxFile)
		if errors.Is(err, pluginapi.ErrTooLarge) {
			return nil, false, fmt.Errorf("%s is too large to apply to", p)
		}
		return data, err == nil, err
	}
}
