// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Creator creates an empty repository as c says, and returns its catalog
// entry. It runs inside a tea.Cmd, off the UI goroutine, in the screen's
// context (see WithContext), so it may do blocking I/O. Its error is shown
// in the form.
type Creator func(ctx context.Context, c repos.Change) (metadata.Repo, error)

// createdMsg is the Creator's answer.
type createdMsg struct {
	repo metadata.Repo
	err  error
}

// WithCreator lets the screen create repositories ("n") through create; a
// nil create leaves it unable to.
func (m Model) WithCreator(create Creator) Model {
	m.create = create
	return m
}

// startCreate shows the form for a new repository, in place of the list.
func (m Model) startCreate() (Model, tea.Cmd) {
	var cmd tea.Cmd
	m.form, cmd = repoform.New(m.styles.form, "create").SetWidth(m.listWidth() - listIndent).Focus()
	m.creating = true
	m.relayout()
	return m, cmd
}

// updateCreating handles messages while the form is shown: it takes every
// key; once it is submitted the repository is created, and once created the
// list reloads and the new repository opens.
func (m Model) updateCreating(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case repoform.SubmitMsg:
		ctx, create := m.ctx, m.create
		c := repos.Change{
			Name:        msg.Name,
			Description: msg.Description,
			Private:     msg.Private,
		}
		return m, func() tea.Msg {
			repo, err := create(ctx, c)
			return createdMsg{
				repo: repo,
				err:  err,
			}
		}
	case repoform.CancelMsg:
		m.creating = false
		m.relayout()
		return m, nil
	case createdMsg:
		m.form = m.form.Done(msg.err)
		if msg.err != nil {
			return m, nil
		}
		m.creating = false
		m.relayout()
		repo := msg.repo
		cmd := tea.Batch(m.loadCmd(), func() tea.Msg { return SelectedMsg{Repo: repo} })
		return m, cmd
	case tea.KeyPressMsg, tea.PasteMsg:
		var cmd tea.Cmd
		m.form, cmd = m.form.Update(msg)
		return m, cmd
	}
	return m, nil
}

// createView is the form for a new repository, under its heading.
func (m Model) createView() string {
	return m.listColumn(m.styles.formTitle.Render("New repository") + "\n\n" + m.form.View())
}
