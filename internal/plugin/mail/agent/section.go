// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"context"
	"fmt"
	"net/http"
	"net/url"
	"slices"
	"strings"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// choice is one of what a repository may take by mail.
type choice struct {
	accepts    api.Accepts
	name, note string
}

// choices are what a repository may take by mail, as the Mail section
// switches between them.
var choices = []choice{
	{api.AcceptsNone, "Closed", "Nothing new is taken by mail: replies to its issues and patches still are."},
	{api.AcceptsIssues, "Issues only", "Issues are taken by mail, patches refused; replies always are."},
	{api.AcceptsAll, "Issues and patches", "Issues and patches are taken by mail."},
}

// sections is the Mail section of a repository's Manage tab: what it takes
// by mail, read from the daemon and set there. While it is public, mail
// that it does not take is refused.
func (m *Mail) sections(ctx context.Context, tc ext.TabContext) []ext.Section {
	return []ext.Section{Section{s: section{
		m:     m,
		ctx:   ctx,
		id:    tc.Repo.Path,
		theme: tc.Theme,
	}}}
}

// section is the Mail section's state; Section is it as a value.
type section struct {
	m     *Mail
	ctx   context.Context
	id    metadata.RepoID
	theme ext.Theme

	read     bool   // the daemon said what it takes
	value    int    // the choice it is, read or saved
	chosen   int    // the choice switched to
	err      string // why it was not read, or not saved
	saving   bool
	selected bool
}

// Section is the section, a value.
type Section struct{ s section }

// readMsg is the daemon's answer, what the repository takes; savedMsg its
// answer to the choice chosen.
type (
	readMsg struct {
		accepts api.Accepts
		err     error
	}
	savedMsg struct {
		chosen int
		err    error
	}
)

func (v Section) Init() tea.Cmd {
	m, ctx, id := v.s.m, v.s.ctx, v.s.id
	return func() tea.Msg {
		var out api.RepoAccepts
		err := m.client.JSON(ctx, http.MethodGet, api.PathAccepts+"?"+url.Values{"repo": {id}}.Encode(), nil, &out)
		if err != nil {
			return readMsg{err: fmt.Errorf("sshtash-mail did not answer: %w", err)}
		}
		m.setAccepts(id, out.Accepts.OrNone())
		return readMsg{accepts: out.Accepts.OrNone()}
	}
}

func (v Section) Title() string                         { return "Mail" }
func (v Section) SetSize(width, height int) ext.Section { return v }

// Typing is a choice switched to, not saved: esc takes it back, and tab
// does not leave it.
func (v Section) Typing() bool { return v.s.read && v.s.chosen != v.s.value || v.s.saving }

func (v Section) Update(msg tea.Msg) (ext.Section, tea.Cmd) {
	s := v.s
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case readMsg:
		i := slices.IndexFunc(choices, func(c choice) bool { return c.accepts == msg.accepts })
		switch {
		case msg.err != nil:
			s.err = "Could not read it: " + msg.err.Error()
		case i < 0:
			s.err = "It is " + string(msg.accepts) + ", which is not one of its choices."
		default:
			s.read, s.value, s.chosen, s.err = true, i, i, ""
		}
	case savedMsg:
		s.saving = false
		if msg.err != nil {
			s.err = "Not saved: " + msg.err.Error()
			break
		}
		s.value, s.err = msg.chosen, ""
	case ext.SelectMsg:
		s.selected = msg.Selected
		if !s.saving {
			s.chosen = s.value
		}
	case tea.KeyPressMsg:
		cmd = s.key(msg)
	}
	return Section{s: s}, cmd
}

// key handles a key: ←/→ and space switch the choice, enter saves it, esc
// takes it back.
func (s *section) key(msg tea.KeyPressMsg) tea.Cmd {
	if !s.read || s.saving {
		return nil
	}
	n := len(choices)
	switch msg.String() {
	case "left":
		s.chosen = (s.chosen + n - 1) % n
	case "right", "space":
		s.chosen = (s.chosen + 1) % n
	case "esc":
		s.chosen, s.err = s.value, ""
	case "enter":
		if s.chosen == s.value {
			return nil
		}
		s.saving = true
		m, ctx, id, chosen := s.m, s.ctx, s.id, s.chosen
		return func() tea.Msg {
			req := api.RepoAccepts{Repo: id, Accepts: choices[chosen].accepts}
			if err := m.client.JSON(ctx, http.MethodPost, api.PathAccepts, req, nil); err != nil {
				return savedMsg{chosen: chosen, err: fmt.Errorf("sshtash-mail did not answer: %w", err)}
			}
			m.setAccepts(id, req.Accepts)
			return savedMsg{chosen: chosen}
		}
	}
	return nil
}

// View draws the choice it is, or is switched to, what that means, and
// what went wrong.
func (v Section) View() string {
	s, th := v.s, v.s.theme
	if !s.read {
		if s.err == "" {
			return th.Note.Render("Loading…")
		}
		return th.Delete.Render(s.err)
	}
	c := choices[s.chosen]
	value := c.name
	if s.selected {
		value = th.Cursor.Render("‹ " + c.name + " ›")
	}
	lines := []string{value}
	if s.chosen != s.value {
		lines[0] += th.Note.Render("  (was " + choices[s.value].name + ")")
	}
	lines = append(lines, th.Note.Render(c.note))
	switch {
	case s.saving:
		lines = append(lines, th.Note.Render("Saving…"))
	case s.err != "":
		lines = append(lines, th.Delete.Render(s.err))
	}
	return strings.Join(lines, "\n")
}

func (v Section) Hints() []keyhint.Binding {
	s := v.s
	if !s.read || s.saving {
		return nil
	}
	hints := []keyhint.Binding{keyhint.Bind("←/→", "switch")}
	if s.chosen != s.value {
		hints = append(hints, keyhint.Bind("enter", "save"), keyhint.Bind("esc", "cancel"))
	}
	return hints
}
