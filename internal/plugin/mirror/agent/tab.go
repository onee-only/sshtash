// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"context"
	"errors"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/cursor"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// sections is the Mirror section of the Manage tab, the admin's, to set
// the mirrors. Anyone else sees what a repository is a mirror of by its
// name (see labels).
func (m *Mirror) sections(ctx context.Context, tc ext.TabContext) []ext.Section {
	t := &tab{m: m, ctx: ctx, repo: tc.Repo, theme: tc.Theme}
	t.reload() // shown at once; read again as it starts waiting (Init)
	return []ext.Section{t.value()}
}

// tab is the Mirror section's state; Section is it as a value.
type tab struct {
	m             *Mirror
	ctx           context.Context
	repo          metadata.Repo
	theme         ext.Theme
	width, height int

	ms      Mirrors
	pending map[string]Pending
	loadErr error

	focused bool   // the admin has the section: the cursor is shown
	cursor  int    // 0 for the pull mirror's row, i+1 for push mirror i
	note    string // the last action's outcome
	confirm bool   // x was pressed: y removes the row's mirror

	form *form
}

// Section is the section, a value.
type Section struct{ t tab }

func (t *tab) value() Section { return Section{t: *t} }

// changedMsg: the mirrors changed, or may have (see ext.Signal).
type changedMsg struct{}

// Init has the section read, and wait for changes, as for a change.
func (v Section) Init() tea.Cmd { return func() tea.Msg { return changedMsg{} } }
func (v Section) Title() string { return "Mirror" }
func (v Section) SetSize(width, height int) ext.Section {
	v.t.width, v.t.height = width, height
	return v
}

// Typing is a form open, or a removal to confirm: the section has every
// key.
func (v Section) Typing() bool             { return v.t.form != nil || v.t.confirm }
func (v Section) View() string             { return v.t.view() }
func (v Section) Hints() []keyhint.Binding { return v.t.hints() }

func (v Section) Update(msg tea.Msg) (ext.Section, tea.Cmd) {
	t := v.t
	if t.form != nil {
		// A copy, of this tab: the old value keeps its own.
		f := *t.form
		f.t, t.form = &t, &f
	}
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case changedMsg:
		// Waiting first, then reading: no change is missed.
		cmd = t.m.store.changed.Wait(t.ctx, changedMsg{})
		t.reload()
	case ext.SelectMsg:
		t.focused, t.note = msg.Selected, ""
	case checkedMsg:
		if t.form != nil && t.form.checking.Is(msg.id) {
			t.form.checked(msg)
		}
	case tea.KeyPressMsg:
		if t.form != nil {
			cmd = t.formKey(msg)
		} else {
			cmd = t.listKey(msg)
		}
	case tea.PasteMsg:
		if t.form != nil {
			cmd = t.form.input(msg)
		}
	}
	return t.value(), cmd
}

// reload reads the mirrors, and how they went.
func (t *tab) reload() {
	t.ms, t.loadErr = t.m.store.mirrors(t.repo.Path)
	pending, err := t.m.store.pending()
	t.loadErr = errors.Join(t.loadErr, err)
	t.pending = map[string]Pending{}
	for _, p := range pending {
		t.pending[p.Host] = p
	}
	t.cursor = min(t.cursor, len(t.ms.Pushes))
}

// selected is the row's mirror: its job, URL, credential and state; ok is
// false for the pull row of a repository that is no mirror.
func (t *tab) selected() (j job, url, cred string, st State, ok bool) {
	if t.cursor == 0 {
		if t.ms.Pull == nil {
			return job{}, "", "", State{}, false
		}
		return job{id: t.repo.Path}, t.ms.Pull.URL, t.ms.Pull.Credential, t.ms.PullState, true
	}
	p := t.ms.Pushes[t.cursor-1]
	return job{id: t.repo.Path, push: p.ID}, p.URL, p.Credential, t.ms.States[p.ID], true
}

func (t *tab) listKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if t.confirm {
		t.confirm = false
		if key != "y" {
			t.note = "Kept."
			return nil
		}
		j, _, _, _, ok := t.selected()
		if !ok {
			return nil
		}
		var err error
		if j.push == "" {
			err = t.m.store.removePull(j.id)
		} else {
			err = t.m.store.removePush(j.id, j.push)
		}
		t.note = "Removed."
		if err != nil {
			t.note = "Could not remove it: " + err.Error()
		}
		t.reload()
		return nil
	}
	t.note = ""
	j, _, cred, st, ok := t.selected()
	switch key {
	case "a":
		return t.open(false)
	case "m":
		return t.open(true)
	case "x":
		if ok {
			t.confirm = true
		}
	case "s":
		if ok {
			t.note = "Syncing…"
			t.m.syncNow(j)
		}
	case "t":
		if ok && st.Unknown != "" {
			t.note = "Trusted " + st.Unknown + "."
			if err := t.m.trust(j.id, st.Unknown, t.pending[st.Unknown].Fingerprint); err != nil {
				t.note = "Could not trust it: " + err.Error()
			}
			t.reload()
		}
	case "p":
		if ok && cred != "" {
			line, err := t.m.publicKey(cred)
			if err != nil {
				t.note = "No public key: " + err.Error()
				return nil
			}
			t.note = "Copied the public key of " + cred + "."
			return tea.SetClipboard(line)
		}
	default:
		// The pull's row, then the pushes'.
		t.cursor, _ = cursor.Move(key, t.cursor, len(t.ms.Pushes)+1, t.height-2)
	}
	return nil
}
