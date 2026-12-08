// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// fakeEditor saves and deletes whatever it is asked.
type fakeEditor struct {
	deletes []string
	err     error
}

func (e *fakeEditor) Update(_ context.Context, _ string, c repos.Change) (metadata.Repo, error) {
	return metadata.Repo{Name: c.Name, Path: "repo", Description: c.Description}, e.err
}

func (e *fakeEditor) Delete(_ context.Context, name string) error {
	e.deletes = append(e.deletes, name)
	return e.err
}

// withEditor offers the Manage tab, saving through e.
func withEditor(e *fakeEditor) func(*Model) {
	return func(m *Model) { *m = m.WithEditor(e) }
}

// emitted runs cmd and the commands its replies start in m, returning the
// messages meant for the screen's parent: UpdatedMsg, DeletedMsg, BackMsg.
func emitted(m Model, cmd tea.Cmd) (Model, []tea.Msg) {
	var out []tea.Msg
	for pending := drive.Replies(cmd); len(pending) > 0; {
		msg := pending[0]
		pending = pending[1:]
		switch msg.(type) {
		case UpdatedMsg, DeletedMsg, BackMsg:
			out = append(out, msg)
			continue
		}
		var next tea.Cmd
		m, next = m.Update(msg)
		pending = append(pending, drive.Replies(next)...)
	}
	return m, out
}

// pressEmitting presses keys, returning what the last tells the parent.
func pressEmitting(m Model, keys ...string) (Model, []tea.Msg) {
	m = drive.Press(m, keys[:len(keys)-1]...)
	m, cmd := m.Update(drive.Key(keys[len(keys)-1]))
	return emitted(m, cmd)
}

func typeInto(m Model, s string) Model {
	for _, c := range s {
		m = drive.Send(m, tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	return m
}

// TestManageTabOffered checks the tab is offered only with an Editor,
// last, and tab reaches it.
func TestManageTabOffered(t *testing.T) {
	repo := metadata.Repo{Name: "readme", Path: "repo"}
	if m := newModel(t, builder(git_util.FileTree), repo); strings.Contains(lineWith(m, "Code"), "Manage") {
		t.Errorf("Manage offered without an Editor: %q", lineWith(m, "Code"))
	}
	m := newModel(t, builder(git_util.FileTree), repo, withEditor(&fakeEditor{}))
	if bar := lineWith(m, "Code"); !strings.Contains(bar, "History") || !strings.HasSuffix(strings.TrimSpace(bar), "Manage") {
		t.Errorf("tab bar = %q, want Manage last", bar)
	}
	if m = drive.Press(m, "shift+tab"); m.tab != tabManage || !strings.Contains(plainView(m), "Deleting a repository removes it") {
		t.Errorf("shift+tab from README: tab %d, view:\n%s", m.tab, plainView(m))
	}
	if !strings.Contains(lineWith(m, "tab switch"), "e edit") {
		t.Errorf("hints = %q, want the tab's", lineWith(m, "tab switch"))
	}
	if m = drive.Press(m, "tab"); m.tab != tabReadme {
		t.Errorf("tab from Manage: tab %d, want README", m.tab)
	}
}

// TestManageTakesKeys checks that while the form or the confirmation is
// shown, the screen's keys are typed instead: q and esc do not leave, tab
// does not switch, b does not pick, ? does not expand the hints.
func TestManageTakesKeys(t *testing.T) {
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "readme", Path: "repo"}, withEditor(&fakeEditor{}))
	m = switchTo(m, tabManage)
	for _, open := range []string{"e", "D"} {
		m := drive.Press(m, open)
		m = typeInto(m, "qb?c")
		m = drive.Press(m, "tab")
		if m.closed || m.tab != tabManage || m.picker.IsOpen() || m.footer.Expanded() || !strings.Contains(plainView(m), "qb?c") {
			t.Errorf("%s: closed %v, tab %d, picker %v, help %v, view:\n%s", open, m.closed, m.tab, m.picker.IsOpen(), m.footer.Expanded(), plainView(m))
		}
		if hint := lineWith(m, "esc cancel"); strings.Contains(hint, "tab switch") || strings.Contains(hint, "copy remote") {
			t.Errorf("%s: hints %q, want only the form's", open, hint)
		}
		if m = drive.Press(m, "esc"); m.closed || !strings.Contains(lineWith(m, "tab switch"), "e edit") {
			t.Errorf("%s, esc: closed %v, hints %q; want the tab back", open, m.closed, lineWith(m, "tab switch"))
		}
	}
}

// TestManageRenames checks a saved rename shows in the header and is told
// to the parent.
func TestManageRenames(t *testing.T) {
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "readme", Path: "repo", Description: "Old words."}, withEditor(&fakeEditor{}))
	m = drive.Press(switchTo(m, tabManage), "e")
	m = typeInto(m, "-renamed")
	m, out := pressEmitting(m, "tab", "enter")
	if len(out) != 1 || out[0].(UpdatedMsg).Repo.Name != "readme-renamed" {
		t.Fatalf("told the parent %+v", out)
	}
	if m.repo.Name != "readme-renamed" || !strings.HasPrefix(strings.TrimSpace(plainView(m)), "readme-renamed") {
		t.Errorf("header after the rename:\n%s", plainView(m))
	}
	if m = m.SetRemoteAddr("ssh://example/readme-renamed.git"); m.remoteAddr != "ssh://example/readme-renamed.git" {
		t.Errorf("remote address %q", m.remoteAddr)
	}
}

// TestManageRenameTellsTabs checks a saved rename is told to the plugin
// tabs, which hold the repository: else an address one shows would stay the
// old name.
func TestManageRenameTellsTabs(t *testing.T) {
	var seen ext.TabContext
	repo := metadata.Repo{Name: "readme", Path: "repo"}
	m := newModel(t, builder(git_util.FileTree), repo,
		withEditor(&fakeEditor{}), withFakeTabs(access.Viewer{Admin: true}, &seen))
	m = drive.Press(switchTo(m, tabManage), "e")
	m = typeInto(m, "-renamed")
	m, _ = pressEmitting(m, "tab", "enter")
	for _, p := range m.plugins {
		if to := p.tab.(fakeTab).renamedTo; to != "readme-renamed" {
			t.Errorf("tab %q told of rename to %q, want readme-renamed", p.tab.Title(), to)
		}
	}
}

// TestManageDeletes checks a deletion leaves the screen, stopping its
// work, and tells the parent.
func TestManageDeletes(t *testing.T) {
	e := &fakeEditor{}
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "readme", Path: "repo"}, withEditor(e))
	m = typeInto(drive.Press(switchTo(m, tabManage), "D"), "readme")
	m, out := pressEmitting(m, "enter")
	if len(e.deletes) != 1 || len(out) != 1 {
		t.Fatalf("deletes %q, told the parent %+v", e.deletes, out)
	}
	if d, ok := out[0].(DeletedMsg); !ok || d.Repo.Name != "readme" || d.Err != nil {
		t.Errorf("told the parent %+v, want DeletedMsg", out[0])
	}
	if !m.closed || m.ctx.Err() == nil {
		t.Errorf("closed %v, ctx %v; want the screen's work stopped", m.closed, m.ctx.Err())
	}
}

// TestManageEmptyRepository checks an empty repository offers the tab,
// the notice in place of Code, and can be deleted from it.
func TestManageEmptyRepository(t *testing.T) {
	empty := func(fs billy.Filesystem) error { return git_util.InitBareRepo(fs, "repo") }
	e := &fakeEditor{}
	m := newModel(t, empty, metadata.Repo{Name: "empty", Path: "repo"}, withEditor(e))
	if bar := lineWith(m, "Code"); !strings.Contains(bar, "Manage") || strings.Contains(bar, "README") || strings.Contains(bar, "History") {
		t.Errorf("tab bar = %q, want Code and Manage", bar)
	}
	if !strings.Contains(plainView(m), "This repository is not initialized.") || m.tab != tabCode {
		t.Errorf("tab %d, view:\n%s", m.tab, plainView(m))
	}
	check := func(state string, m Model) {
		t.Helper()
		if n := len(strings.Split(m.View(), "\n")); n != m.height {
			t.Errorf("%s: %d lines, want %d", state, n, m.height)
		}
	}
	check("the notice", m)
	if m = drive.Press(m, "tab"); m.tab != tabManage || !strings.Contains(plainView(m), "Deleting a repository") {
		t.Fatalf("tab: tab %d, view:\n%s", m.tab, plainView(m))
	}
	check("Manage", m)
	if !strings.Contains(lineWith(m, "tab switch"), "e edit") {
		t.Errorf("hints = %q", lineWith(m, "tab switch"))
	}
	m = typeInto(drive.Press(m, "D"), "empty")
	check("the confirmation", m)
	if _, out := pressEmitting(m, "enter"); len(e.deletes) != 1 || len(out) != 1 {
		t.Errorf("deletes %q, told the parent %+v", e.deletes, out)
	}
}

// TestManageFillsScreen checks the screen keeps its height on the tab.
func TestManageFillsScreen(t *testing.T) {
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "readme", Path: "repo"}, withEditor(&fakeEditor{}))
	m = switchTo(m, tabManage)
	for _, s := range []Model{m, drive.Press(m, "e"), drive.Press(m, "D")} {
		if n := len(strings.Split(s.View(), "\n")); n != s.height {
			t.Errorf("%d lines, want %d:\n%s", n, s.height, plainView(s))
		}
	}
}

// TestManageFollowsWidth checks the form widens with the screen.
func TestManageFollowsWidth(t *testing.T) {
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "readme", Path: "repo"}, func(m *Model) {
		*m = m.SetSize(40, 30)
		*m = m.WithEditor(&fakeEditor{})
	})
	m = drive.Send(m, tea.WindowSizeMsg{Width: 100, Height: 30})
	long := strings.Repeat("w", 50)
	m = typeInto(drive.Press(switchTo(m, tabManage), "e", "tab"), long)
	if !strings.Contains(plainView(m), long) {
		t.Errorf("widened, the form cuts the description:\n%s", plainView(m))
	}
}

// fakeSection is a plugin's section of the Manage tab: it shows the keys
// it was given, and whether it is selected and started.
type fakeSection struct {
	started, selected bool
	keys              []string
}

func (f fakeSection) Init() tea.Cmd                { return func() tea.Msg { return started{} } }
func (f fakeSection) Title() string                { return "Mail" }
func (f fakeSection) SetSize(int, int) ext.Section { return f }
func (f fakeSection) Typing() bool                 { return false }
func (f fakeSection) Hints() []keyhint.Binding     { return nil }
func (f fakeSection) View() string {
	return fmt.Sprintf("started=%v selected=%v keys=%s", f.started, f.selected, strings.Join(f.keys, ","))
}

func (f fakeSection) Update(msg tea.Msg) (ext.Section, tea.Cmd) {
	switch msg := msg.(type) {
	case started:
		f.started = true
	case ext.SelectMsg:
		f.selected = msg.Selected
	case tea.KeyPressMsg:
		f.keys = append(f.keys, msg.String())
	}
	return f, nil
}

// TestManageSections checks the plugins' sections are made for the
// repository and the admin, started as the screen opens, shown on the
// Manage tab, and s selects them there, which then take the keys, esc and
// q stepping back out of them, not off the screen; without the tab, none
// are made.
func TestManageSections(t *testing.T) {
	var asked []ext.TabContext
	sections := func(_ context.Context, tc ext.TabContext) []ext.Section {
		asked = append(asked, tc)
		return []ext.Section{fakeSection{}}
	}
	repo := metadata.Repo{Name: "readme", Path: "repo"}
	m := newModel(t, builder(git_util.FileTree), repo, withEditor(&fakeEditor{}), func(m *Model) { *m = m.WithSections(sections) })
	m = switchTo(m, tabManage)
	if len(asked) != 1 || asked[0].Repo.Name != "readme" || !asked[0].Viewer.Admin || !strings.Contains(plainView(m), "Mail\n\nstarted=true selected=false") {
		t.Fatalf("asked %+v:\n%s", asked, plainView(m))
	}
	if m = drive.Press(m, "s", "b", "x"); m.tab != tabManage || m.picker.IsOpen() || !strings.Contains(plainView(m), "selected=true keys=b,x") {
		t.Errorf("s, b, x:\n%s", plainView(m))
	}
	if m = drive.Press(m, "q"); m.closed || m.tab != tabManage || !strings.Contains(plainView(m), "selected=false keys=b,x") {
		t.Errorf("q: closed %v:\n%s", m.closed, plainView(m))
	}
	if m = drive.Press(m, "s", "esc"); m.closed || m.tab != tabManage || !strings.Contains(plainView(m), "selected=false keys=b,x") {
		t.Errorf("s, esc: closed %v:\n%s", m.closed, plainView(m))
	}

	newModel(t, builder(git_util.FileTree), repo, func(m *Model) { *m = m.WithSections(sections) })
	if len(asked) != 1 {
		t.Errorf("made without the Manage tab: %v", asked)
	}
}
