// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/git"
)

// Request tracking. Every load is tagged with an id from one process-wide
// sequence, and the Model remembers the id of the latest request of each
// kind. A reply is applied only if it carries that id, so replies that arrive
// late or out of order (the user paged twice, switched refs, or left and
// opened another repository) are dropped instead of overwriting newer state.
// Ids are unique across Model instances, so a reply meant for a screen that
// has since been replaced can never match.

var reqSeq atomic.Uint64

// track stamps a new request id into slot and returns it.
func track(slot *uint64) uint64 {
	*slot = reqSeq.Add(1)
	return *slot
}

// requests holds the id of the latest request of each kind.
type requests struct {
	open, head, refs, commit, find uint64
	// path: the Target's path, at the revision then; 0 once another is
	// pinned. labels: the plugins' notes.
	path, labels uint64
}

// Loaded-data messages. Each carries its request id, so a reply to a request
// made since is dropped.
type (
	openedMsg struct {
		id  uint64
		git Git
		err error
	}
	headLoadedMsg struct {
		id  uint64
		ref git.Ref
		err error
	}
	refsLoadedMsg struct {
		id       uint64
		branches []git.Ref
		tags     []git.Ref
		err      error
	}
	commitLoadedMsg struct {
		id     uint64
		commit *git.Commit
		err    error
	}
)

// openCmd opens the repository through the injected Opener.
func (m *Model) openCmd() tea.Cmd {
	id := track(&m.req.open)
	open, repo := m.open, m.repo
	return func() tea.Msg {
		g, err := open(repo)
		return openedMsg{
			id:  id,
			git: g,
			err: err,
		}
	}
}

// loadHeadCmd resolves HEAD to the default revision.
func (m *Model) loadHeadCmd() tea.Cmd {
	id := track(&m.req.head)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		ref, err := g.HeadRef(ctx)
		return headLoadedMsg{
			id:  id,
			ref: ref,
			err: err,
		}
	}
}

// loadRefsCmd loads the branch and tag lists for the picker.
func (m *Model) loadRefsCmd() tea.Cmd {
	id := track(&m.req.refs)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		branches, err := g.Branches(ctx)
		if err != nil {
			return refsLoadedMsg{
				id:  id,
				err: err,
			}
		}
		tags, err := g.Tags(ctx)
		if err != nil {
			return refsLoadedMsg{
				id:       id,
				branches: branches,
				err:      err,
			}
		}
		return refsLoadedMsg{
			id:       id,
			branches: branches,
			tags:     tags,
		}
	}
}

// resolveCmd resolves a selected ref (by its full name) to the commit it
// points at right now. That commit's hash then pins every other load.
func (m *Model) resolveCmd(full string) tea.Cmd {
	id := track(&m.req.commit)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		c, err := g.Commit(ctx, full)
		return commitLoadedMsg{
			id:     id,
			commit: c,
			err:    err,
		}
	}
}
