// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strconv"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
)

// tooLargeNote says how large is too large to display (browse.MaxBlobSize).
var tooLargeNote = "over " + strconv.Itoa(browse.MaxBlobSize>>20) + " MiB"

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
	open, head, refs, commit, hash uint64
	// diffList and diffFile are the diff view's (see diff.go), which shows
	// a commit of its own rather than the pinned revision.
	diffList, diffFile uint64
	rev                revRequests
}

// revRequests are the loads for the pinned revision, forgotten together when
// another revision is pinned.
type revRequests struct {
	readme, tree, log, file, highlight, blame uint64
}

// Loaded-data messages. Each carries its request id, plus the revision (and
// directory) it was produced for so the reply can be cached under it.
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
	readmeLoadedMsg struct {
		id    uint64
		rev   string
		found bool
		name  string
		raw   string
		err   error
	}
	treeLoadedMsg struct {
		id      uint64
		rev     string
		dir     string // the directory listed
		entries []git.TreeEntry
		err     error
		missing string // the directory asked for, when it was not found and dir is its nearest ancestor
	}
	logLoadedMsg struct {
		id      uint64
		rev     string
		page    int // 0-based page index this reply is for
		commits []git.Commit
		hasNext bool // whether commits exist beyond this page
		err     error
	}
	hashResolvedMsg struct {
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
		return openedMsg{id: id, git: g, err: err}
	}
}

// loadHeadCmd resolves HEAD to the default revision.
func (m *Model) loadHeadCmd() tea.Cmd {
	id := track(&m.req.head)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		ref, err := g.HeadRef(ctx)
		return headLoadedMsg{id: id, ref: ref, err: err}
	}
}

// loadRefsCmd loads the branch and tag lists for the picker.
func (m *Model) loadRefsCmd() tea.Cmd {
	id := track(&m.req.refs)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		branches, err := g.Branches(ctx)
		if err != nil {
			return refsLoadedMsg{id: id, err: err}
		}
		tags, err := g.Tags(ctx)
		if err != nil {
			return refsLoadedMsg{id: id, branches: branches, err: err}
		}
		return refsLoadedMsg{id: id, branches: branches, tags: tags}
	}
}

// resolveCmd resolves a selected ref (by its full name) to the commit it
// points at right now. That commit's hash then pins every other load.
func (m *Model) resolveCmd(full string) tea.Cmd {
	id := track(&m.req.commit)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		c, err := g.Commit(ctx, full)
		return commitLoadedMsg{id: id, commit: c, err: err}
	}
}

// resolveHashCmd expands a commit hash prefix typed in the picker.
func (m *Model) resolveHashCmd(prefix string) tea.Cmd {
	id := track(&m.req.hash)
	ctx, g := m.ctx, m.git
	return func() tea.Msg {
		c, err := g.ResolveCommit(ctx, prefix)
		return hashResolvedMsg{id: id, commit: c, err: err}
	}
}

// loadReadmeCmd finds and loads the revision's README markdown, if any.
func (m *Model) loadReadmeCmd() tea.Cmd {
	id := track(&m.req.rev.readme)
	ctx, g, rev := m.ctx, m.git, m.rev
	return func() tea.Msg {
		readme, err := browse.ReadReadme(ctx, g, rev)
		return readmeLoadedMsg{id: id, rev: rev, found: readme.Name != "", name: readme.Name, raw: readme.Raw, err: err}
	}
}

// loadTreeCmd lists the entries under dir at the pinned revision. A dir the
// revision does not have is replaced by its nearest ancestor that it does.
func (m *Model) loadTreeCmd(dir string) tea.Cmd {
	id := track(&m.req.rev.tree)
	ctx, g, rev := m.ctx, m.git, m.rev
	return func() tea.Msg {
		msg := treeLoadedMsg{id: id, rev: rev}
		msg.dir, msg.entries, msg.err = browse.NearestDir(ctx, g, rev, dir)
		if msg.dir != dir {
			msg.missing = dir
		}
		return msg
	}
}

// loadLogCmd loads one page of the pinned revision's history through the
// revision's pager, which keeps one walk open across pages (see
// browse.Pager). A new pinned revision gets a new pager, and the old one is
// closed.
func (m *Model) loadLogCmd(page int) tea.Cmd {
	id := track(&m.req.rev.log)
	if m.pager == nil || m.pager.Rev() != m.rev {
		m.closePager()
		m.pager = browse.NewPager(m.git, m.rev)
	}
	ctx, pager, rev, size := m.ctx, m.pager, m.rev, m.pageSize
	return func() tea.Msg {
		commits, hasNext, err := pager.Page(ctx, page, size)
		return logLoadedMsg{id: id, rev: rev, page: page, commits: commits, hasNext: hasNext, err: err}
	}
}

// closePager closes the History tab's pager, if there is one.
func (m *Model) closePager() {
	if m.pager != nil {
		m.pager.Close()
		m.pager = nil
	}
}
