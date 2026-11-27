// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/git"
)

// maxBlobSize caps how large a README or a file is loaded; anything bigger is
// reported (see tooLargeNote) instead of being read into memory.
const maxBlobSize = 1 << 20

// tooLargeNote says how large is too large to display.
var tooLargeNote = "over " + strconv.Itoa(maxBlobSize>>20) + " MiB"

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
	g := m.git
	return func() tea.Msg {
		ref, err := g.HeadRef(context.Background())
		return headLoadedMsg{id: id, ref: ref, err: err}
	}
}

// loadRefsCmd loads the branch and tag lists for the picker.
func (m *Model) loadRefsCmd() tea.Cmd {
	id := track(&m.req.refs)
	g := m.git
	return func() tea.Msg {
		branches, err := g.Branches(context.Background())
		if err != nil {
			return refsLoadedMsg{id: id, err: err}
		}
		tags, err := g.Tags(context.Background())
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
	g := m.git
	return func() tea.Msg {
		c, err := g.Commit(context.Background(), full)
		return commitLoadedMsg{id: id, commit: c, err: err}
	}
}

// resolveHashCmd expands a commit hash prefix typed in the picker.
func (m *Model) resolveHashCmd(prefix string) tea.Cmd {
	id := track(&m.req.hash)
	g := m.git
	return func() tea.Msg {
		c, err := g.ResolveCommit(context.Background(), prefix)
		return hashResolvedMsg{id: id, commit: c, err: err}
	}
}

// loadReadmeCmd finds and loads the revision's README markdown, if any.
func (m *Model) loadReadmeCmd() tea.Cmd {
	id := track(&m.req.rev.readme)
	g, rev := m.git, m.rev
	return func() tea.Msg {
		entries, err := g.Tree(context.Background(), rev, "")
		if err != nil {
			return readmeLoadedMsg{id: id, rev: rev, err: err}
		}
		readme, ok := pickReadme(entries)
		if !ok {
			return readmeLoadedMsg{id: id, rev: rev, found: false}
		}
		name := readme.Name
		content, err := g.Blob(context.Background(), readme.Hash, maxBlobSize)
		if err != nil {
			return readmeLoadedMsg{id: id, rev: rev, found: true, name: name, err: err}
		}
		return readmeLoadedMsg{id: id, rev: rev, found: true, name: name, raw: string(content)}
	}
}

// loadTreeCmd lists the entries under dir at the pinned revision. A dir the
// revision does not have is replaced by its nearest ancestor that it does.
func (m *Model) loadTreeCmd(dir string) tea.Cmd {
	id := track(&m.req.rev.tree)
	g, rev := m.git, m.rev
	return func() tea.Msg {
		msg := treeLoadedMsg{id: id, rev: rev}
		msg.dir, msg.entries, msg.err = nearestTree(context.Background(), g, rev, dir)
		if msg.dir != dir {
			msg.missing = dir
		}
		return msg
	}
}

// nearestTree lists dir at rev or, if rev does not have it, its nearest
// ancestor that it does, returning the directory listed. Errors other than a
// missing path are returned as they are, for dir itself.
func nearestTree(ctx context.Context, g Git, rev, dir string) (string, []git.TreeEntry, error) {
	for {
		entries, err := g.Tree(ctx, rev, dir)
		if dir == "" || !errors.Is(err, git.ErrPathNotFound) {
			return dir, entries, err
		}
		dir = parentDir(dir)
	}
}

// loadLogCmd loads one page of the pinned revision's history through the
// revision's pager, which keeps one walk open across pages (see
// historyPager). A new pinned revision gets a new pager.
func (m *Model) loadLogCmd(page int) tea.Cmd {
	id := track(&m.req.rev.log)
	if m.pager == nil || m.pager.rev != m.rev {
		m.pager = newHistoryPager(m.git, m.rev)
	}
	pager, rev, size := m.pager, m.rev, m.pageSize
	return func() tea.Msg {
		commits, hasNext, err := pager.page(context.Background(), page, size)
		return logLoadedMsg{id: id, rev: rev, page: page, commits: commits, hasNext: hasNext, err: err}
	}
}

// pickReadme chooses the best README among a directory's entries: a Markdown
// README is preferred, then any file whose name is "readme" (case-insensitive,
// ignoring extension). ok is false when none is present.
func pickReadme(entries []git.TreeEntry) (readme git.TreeEntry, ok bool) {
	var fallback *git.TreeEntry
	for _, e := range entries {
		if e.Kind != git.EntryFile {
			continue
		}
		lower := strings.ToLower(e.Name)
		switch {
		case lower == "readme.md" || lower == "readme.markdown":
			return e, true
		case lower == "readme" || strings.HasPrefix(lower, "readme."):
			if fallback == nil {
				fallback = &e
			}
		}
	}
	if fallback == nil {
		return git.TreeEntry{}, false
	}
	return *fallback, true
}
