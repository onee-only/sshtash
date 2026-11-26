// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"errors"
	"strings"
	"sync/atomic"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-git/v6/plumbing"

	"github.com/onee-only/sshtash/internal/git"
)

const (
	// readmeMaxSize caps how large a README is loaded and rendered; anything
	// bigger is reported instead of being read into memory.
	readmeMaxSize = 1 << 20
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
	open, head, refs, commit, readme, tree, log, hash, file, highlight uint64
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
		head, err := g.HeadRef()
		if err != nil {
			return headLoadedMsg{id: id, err: err}
		}
		return headLoadedMsg{id: id, ref: refFromHead(head)}
	}
}

// refFromHead turns HEAD into the ref the screen selects: the branch it
// points at (HEAD is never detached).
func refFromHead(head *plumbing.Reference) git.Ref {
	return git.Ref{
		Name: head.Name().Short(),
		Full: head.Name().String(),
		Kind: git.RefBranch,
		Hash: head.Hash().String(),
	}
}

// loadRefsCmd loads the branch and tag lists for the picker.
func (m *Model) loadRefsCmd() tea.Cmd {
	id := track(&m.req.refs)
	g := m.git
	return func() tea.Msg {
		branches, err := g.Branches()
		if err != nil {
			return refsLoadedMsg{id: id, err: err}
		}
		tags, err := g.Tags()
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
		c, err := g.Commit(full)
		return commitLoadedMsg{id: id, commit: c, err: err}
	}
}

// resolveHashCmd expands a commit hash prefix typed in the picker.
func (m *Model) resolveHashCmd(prefix string) tea.Cmd {
	id := track(&m.req.hash)
	g := m.git
	return func() tea.Msg {
		c, err := g.ResolveCommit(prefix)
		return hashResolvedMsg{id: id, commit: c, err: err}
	}
}

// loadReadmeCmd finds and loads the revision's README markdown, if any.
func (m *Model) loadReadmeCmd() tea.Cmd {
	id := track(&m.req.readme)
	g, rev := m.git, m.rev
	return func() tea.Msg {
		entries, err := g.Tree(rev, "")
		if err != nil {
			return readmeLoadedMsg{id: id, rev: rev, err: err}
		}
		readme, ok := pickReadme(entries)
		if !ok {
			return readmeLoadedMsg{id: id, rev: rev, found: false}
		}
		name := readme.Name
		content, err := g.Blob(readme.Hash, readmeMaxSize)
		if err != nil {
			return readmeLoadedMsg{id: id, rev: rev, found: true, name: name, err: err}
		}
		return readmeLoadedMsg{id: id, rev: rev, found: true, name: name, raw: string(content)}
	}
}

// loadTreeCmd lists the entries under dir at the pinned revision. A dir the
// revision does not have is replaced by its nearest ancestor that it does.
func (m *Model) loadTreeCmd(dir string) tea.Cmd {
	id := track(&m.req.tree)
	g, rev := m.git, m.rev
	return func() tea.Msg {
		msg := treeLoadedMsg{id: id, rev: rev}
		msg.dir, msg.entries, msg.err = nearestTree(g, rev, dir)
		if msg.dir != dir {
			msg.missing = dir
		}
		return msg
	}
}

// nearestTree lists dir at rev or, if rev does not have it, its nearest
// ancestor that it does, returning the directory listed. Errors other than a
// missing path are returned as they are, for dir itself.
func nearestTree(g Git, rev, dir string) (string, []git.TreeEntry, error) {
	for {
		entries, err := g.Tree(rev, dir)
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
	id := track(&m.req.log)
	if m.pager == nil || m.pager.rev != m.rev {
		m.pager = newHistoryPager(m.git, m.rev)
	}
	pager, rev, size := m.pager, m.rev, m.pageSize
	return func() tea.Msg {
		commits, hasNext, err := pager.page(page, size)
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
