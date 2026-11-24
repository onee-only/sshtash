// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/git"
)

// Loaded-data messages. Each carries the revision (and, for the tree, the
// directory) it was produced for, so the Model can ignore replies that arrive
// after the user has moved on.
type (
	refsLoadedMsg struct {
		branches []git.Ref
		tags     []git.Ref
		err      error
	}
	commitLoadedMsg struct {
		ref    string
		commit *git.Commit
		err    error
	}
	readmeLoadedMsg struct {
		ref   string
		found bool
		name  string
		raw   string
		err   error
	}
	treeLoadedMsg struct {
		ref     string
		dir     string
		entries []git.TreeEntry
		err     error
	}
	logLoadedMsg struct {
		ref       string
		page      int    // 0-based page index this reply is for
		start     string // the start rev/hash this page was loaded from
		commits   []git.Commit
		nextStart string // start hash of the following page, "" at the end
		err       error
	}
)

// loadRefsCmd loads the branch and tag lists for the picker.
func (m Model) loadRefsCmd() tea.Cmd {
	g := m.git
	return func() tea.Msg {
		branches, berr := g.Branches()
		tags, terr := g.Tags()
		err := berr
		if err == nil {
			err = terr
		}
		return refsLoadedMsg{branches: branches, tags: tags, err: err}
	}
}

// loadCommitCmd resolves a revision to its tip commit for the control row.
func (m Model) loadCommitCmd(ref string) tea.Cmd {
	g := m.git
	return func() tea.Msg {
		c, err := g.Commit(ref)
		return commitLoadedMsg{ref: ref, commit: c, err: err}
	}
}

// loadReadmeCmd finds and loads the revision's README markdown, if any.
func (m Model) loadReadmeCmd(ref string) tea.Cmd {
	g := m.git
	return func() tea.Msg {
		entries, err := g.Tree(ref, "")
		if err != nil {
			return readmeLoadedMsg{ref: ref, err: err}
		}
		name := pickReadme(entries)
		if name == "" {
			return readmeLoadedMsg{ref: ref, found: false}
		}
		content, err := g.Blob(ref, name)
		if err != nil {
			return readmeLoadedMsg{ref: ref, err: err}
		}
		return readmeLoadedMsg{ref: ref, found: true, name: name, raw: string(content)}
	}
}

// loadTreeCmd lists the entries under dir at the given revision.
func (m Model) loadTreeCmd(ref, dir string) tea.Cmd {
	g := m.git
	return func() tea.Msg {
		entries, err := g.Tree(ref, dir)
		return treeLoadedMsg{ref: ref, dir: dir, entries: entries, err: err}
	}
}

// loadLogCmd loads one page of the revision's commit history, starting at the
// commit start (the revision itself for the first page, or a recorded page
// boundary hash for later pages). It fetches one commit beyond the page to
// learn whether a next page exists and where it begins.
func (m Model) loadLogCmd(ref, start string, page int) tea.Cmd {
	g := m.git
	size := m.pageSize
	return func() tea.Msg {
		commits, err := g.Log(start, size+1)
		if err != nil {
			return logLoadedMsg{ref: ref, page: page, start: start, err: err}
		}
		var nextStart string
		if len(commits) > size {
			nextStart = commits[size].Hash
			commits = commits[:size]
		}
		return logLoadedMsg{ref: ref, page: page, start: start, commits: commits, nextStart: nextStart}
	}
}

// pickReadme chooses the best README among a directory's entries: a Markdown
// README is preferred, then any file whose name is "readme" (case-insensitive,
// ignoring extension). It returns "" when none is present.
func pickReadme(entries []git.TreeEntry) string {
	var fallback string
	for _, e := range entries {
		if e.Kind != git.EntryFile {
			continue
		}
		lower := strings.ToLower(e.Name)
		switch {
		case lower == "readme.md" || lower == "readme.markdown":
			return e.Name
		case lower == "readme" || strings.HasPrefix(lower, "readme."):
			if fallback == "" {
				fallback = e.Name
			}
		}
	}
	return fallback
}
