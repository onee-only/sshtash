// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/code"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/file"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/internal/frontend/detail/components/picker"
	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/git"
)

// backLimit caps how many previous revisions the back stack remembers; the
// oldest are dropped first.
const backLimit = 100

// revState is a revision as the user left it, kept on the back stack: the
// selected ref and the commit it was pinned to, the active tab, the Code
// directory and entry under the cursor, and the History page and commit under
// the cursor.
type revState struct {
	ref     git.Ref
	rev     string // "" if the ref had not resolved yet
	tab     tab
	code    code.Place
	history history.Place
	file    file.Place // the open file, if any, as it was left
}

// fallbackRef selects the first branch (or, without branches, the first tag)
// when HEAD does not resolve but the repository has refs (HEAD names a branch
// that was never created, for example), so the screen still has something to
// show.
func (m Model) fallbackRef() (Model, tea.Cmd) {
	if !m.head.none || m.ref.Full != "" || m.goal.rev != "" {
		return m, nil // or a Target's revision is being found
	}
	switch {
	case len(m.refs.branches) > 0:
		return m.selectRef(m.refs.branches[0])
	case len(m.refs.tags) > 0:
		return m.selectRef(m.refs.tags[0])
	}
	if m.uninitialized() && m.tab == tabReadme {
		m.tab = tabCode // where the notice is
	}
	return m, nil
}

// openPicker opens the ref picker to move to another revision, seeded on
// the current ref.
func (m Model) openPicker() (Model, tea.Cmd) {
	m.pickerBase = false
	m.picker = m.picker.Open(m.pickerOptions(m.ref.Full, ""))
	return m, nil
}

// openComparePicker opens the ref picker to choose what the open diff's
// commit is compared against, seeded on the current base, else on HEAD's
// ref (most often the default branch).
func (m Model) openComparePicker() (Model, tea.Cmd) {
	seed := m.diff.Base().Full
	if seed == "" {
		seed = m.head.ref.Full
	}
	m.pickerBase = true
	m.picker = m.picker.Open(m.pickerOptions(seed, "Compare "+git.ShortHash(m.diff.Commit())+" against"))
	return m, nil
}

// pickerOptions opens the picker on the refs listed so far.
func (m Model) pickerOptions(seed, title string) picker.Options {
	return picker.Options{
		Branches: m.refs.branches,
		Tags:     m.refs.tags,
		Loaded:   m.refs.loaded,
		Err:      m.refs.err,
		Seed:     seed,
		Title:    title,
		Resolve:  m.git.ResolveCommit,
	}
}

// jumpTo moves to another revision, remembering the current one on the back
// stack so esc can return to it. Choosing the ref already shown re-resolves it
// (picking up a moved branch) without adding to the stack. The user's choice
// is kept over a Target's revision still being found.
func (m Model) jumpTo(ref git.Ref) (Model, tea.Cmd) {
	m.goal.rev, m.req.find = "", 0
	if m.ref.Full != "" && ref.Full != m.ref.Full {
		if len(m.back) == backLimit {
			m.back = append(m.back[:0:0], m.back[1:]...)
		}
		m.back = append(m.back, m.snapshot())
	}
	return m.selectRef(ref)
}

// snapshot records the current revision as the user is leaving it.
func (m Model) snapshot() revState {
	s := revState{
		ref:  m.ref,
		rev:  m.rev,
		tab:  m.tab,
		code: m.code.Place(),
	}
	s.history = m.history.Place()
	s.file = m.file.Place()
	return s
}

// goBack returns to the most recent revision on the back stack, pinned to the
// same commit it showed (even if its branch has moved since) and with its tab,
// Code directory and History page restored once they load.
func (m Model) goBack() (Model, tea.Cmd) {
	s := m.back[len(m.back)-1]
	m.back = m.back[:len(m.back)-1]

	pin := s.rev
	if pin == "" {
		pin = s.ref.Full
	}
	m, cmd := m.pin(s.ref, pin)
	m.tab = s.tab
	m.code = m.code.Resume(s.code)
	m.history = m.history.Resume(s.history)
	m.file = m.file.Resume(s.file)
	return m, cmd
}

// selectRef makes ref the active revision and resolves it to the commit it
// points at now; the tabs load once that commit is known (see loadPinned).
// Selecting the current ref again re-resolves it, picking up a moved branch.
func (m Model) selectRef(ref git.Ref) (Model, tea.Cmd) {
	return m.pin(ref, ref.Full)
}

// pin makes ref the active revision, resolving rev (its full name, or the
// commit it was pinned to before) to the commit every tab then reads.
func (m Model) pin(ref git.Ref, rev string) (Model, tea.Cmd) {
	if ref.Full != m.ref.Full {
		// A new ref starts at the root, unless a file is open: that
		// stays open, if the new revision has it.
		dir := ""
		if m.file.IsOpen() {
			dir = browse.ParentDir(m.file.Path())
		}
		m.code = m.code.Show(dir, "")
	}
	m.code = m.code.Reset()
	m.readme = m.readme.Reset()
	m.file = m.file.Reset()
	m.history = m.history.Reset()
	m.ref = ref
	m.rev = ""
	m.req.path = 0 // the Target's path, if it is being found, is not shown
	m.tipCommit, m.tipErr = nil, nil
	cmd := m.resolveCmd(rev)
	return m, cmd
}

// loadPinned starts the loads for a freshly pinned revision: the README (so
// the tab bar knows whether to offer it) and the active tab's content.
func (m *Model) loadPinned() tea.Cmd {
	var cmd tea.Cmd
	m.readme, cmd = m.readme.Load(m.git, m.rev)
	return tea.Batch(cmd, m.ensureTabLoaded())
}
