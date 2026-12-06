// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// aimed is newModel's configure opening the screen at t.
func aimed(t Target) func(*Model) {
	return func(m *Model) { *m = m.WithTarget(t) }
}

func TestTargetRevision(t *testing.T) {
	repo := metadata.Repo{Name: "tagged", Path: "repo"}
	m := newModel(t, builder(git_util.Tagged), repo, aimed(Target{Rev: "v0.1.0"}))
	if m.ref.Name != "v0.1.0" || m.ref.Kind != git.RefTag || m.notice != "" {
		t.Errorf("ref = %+v, notice %q; want the tag v0.1.0", m.ref, m.notice)
	}

	// One not there opens HEAD's, saying so until the next key.
	m = newModel(t, builder(git_util.Tagged), repo, aimed(Target{Rev: "nope"}))
	if m.ref.Full != m.head.ref.Full || m.rev == "" {
		t.Errorf("ref = %+v; want HEAD's, %+v", m.ref, m.head.ref)
	}
	want := "nope: no such revision, showing " + m.head.ref.Name
	if !strings.Contains(lineWith(m, m.head.ref.Name), want) {
		t.Errorf("the control row does not say %q:\n%s", want, plainView(m))
	}
	if m = drive.Press(m, "j"); strings.Contains(plainView(m), want) {
		t.Error("the notice outlasted a key")
	}
}

// TestTargetRevisionChosenOver checks a revision the user chose as the
// screen opens is kept over HEAD's, or a Target's, found after.
func TestTargetRevisionChosenOver(t *testing.T) {
	repo := metadata.Repo{Name: "tagged", Path: "repo"}
	m := newModel(t, builder(git_util.Tagged), repo)
	if len(m.refs.tags) == 0 {
		t.Fatal("no tags")
	}
	// As it opens: no revision yet, HEAD and a Target's being found.
	m.ref, m.rev = git.Ref{}, ""
	m.goal.rev = m.refs.tags[0].Name
	find, head := m.findRevCmd(m.goal.rev), m.loadHeadCmd()

	chosen := m.refs.branches[0]
	m, cmd := m.jumpTo(chosen)
	m = drive.Run(m, cmd)
	m = drive.Run(m, head)
	m = drive.Run(m, find)
	if m.ref.Full != chosen.Full || m.rev == "" {
		t.Errorf("ref = %+v; want the one chosen, %+v", m.ref, chosen)
	}
}

func TestTargetPath(t *testing.T) {
	repo := metadata.Repo{Name: "file-tree", Path: "repo"}
	m := newModel(t, builder(git_util.FileTree), repo, aimed(Target{Path: "internal"}))
	if m.tab != tabCode || m.code.Dir() != "internal" || m.file.IsOpen() {
		t.Errorf("tab %v, dir %q, file %q; want the Code tab in internal", m.tab, m.code.Dir(), m.file.Path())
	}
	m = newModel(t, builder(git_util.FileTree), repo, aimed(Target{Path: "go.mod"}))
	if !m.file.IsOpen() || m.file.Path() != "go.mod" || !strings.Contains(plainView(m), "module") {
		t.Errorf("file %q; want go.mod shown:\n%s", m.file.Path(), plainView(m))
	}
	// Closed, it is left for its directory, on it.
	if m = drive.Press(m, "esc"); m.tab != tabCode || m.code.Place().Entry != "go.mod" {
		t.Errorf("closing go.mod: tab %v, place %+v", m.tab, m.code.Place())
	}
	m = newModel(t, builder(git_util.FileTree), repo, aimed(Target{Path: "internal/nope/x.go"}))
	if m.tab != tabCode || m.code.Dir() != "internal" || !strings.Contains(plainView(m), "nope/x.go not found") {
		t.Errorf("a path not there: tab %v, dir %q:\n%s", m.tab, m.code.Dir(), plainView(m))
	}
}

// linkTab is a fake tab an address can open: its item 3, if it has.
type linkTab struct {
	fakeTab
	has  bool
	open bool
}

func (l linkTab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	t, cmd := l.fakeTab.Update(msg)
	l.fakeTab = t.(fakeTab)
	return l, cmd
}

func (l linkTab) SetSize(w, h int) ext.Tab {
	l.fakeTab = l.fakeTab.SetSize(w, h).(fakeTab)
	return l
}

func (l linkTab) Goto(it address.Item) (ext.Tab, tea.Cmd, bool) {
	found := l.has && it.Num == 3
	l.open = found
	return l, func() tea.Msg { return ext.GotoMsg{Found: found} }, true
}

func (l linkTab) Link() address.Item {
	if !l.open {
		return address.Item{}
	}
	return address.Item{Num: 3, Patch: true}
}

// withLinkTabs offers two tabs, Alpha and Beta, whose item 3 Beta has.
func withLinkTabs(m *Model) {
	*m = m.WithTabs(func(context.Context, ext.TabContext) []ext.Tab {
		return []ext.Tab{linkTab{fakeTab: fakeTab{title: "Alpha"}}, linkTab{fakeTab: fakeTab{title: "Beta"}, has: true}}
	}, access.Viewer{})
}

func TestTargetItem(t *testing.T) {
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withLinkTabs, aimed(Target{Item: address.Item{Num: 3}}))
	if m.tab != tabPlugin+1 || m.notice != "" {
		t.Errorf("tab %v, notice %q; want Beta's", m.tab, m.notice)
	}
	// y copies it to be shown, Y as it is raw, with its patches.
	if m, _ = m.Update(drive.Key("y")); !strings.HasSuffix(m.notice, "ssh -t example poem:3") {
		t.Errorf("y: %q", m.notice)
	}
	if m, _ = m.Update(drive.Key("Y")); !strings.HasSuffix(m.notice, "ssh example poem:3.patch --raw") {
		t.Errorf("Y: %q", m.notice)
	}

	m = newModel(t, builder(git_util.LinearHistory), repo, withLinkTabs, aimed(Target{Item: address.Item{Num: 4}}))
	if m.tab == tabPlugin+1 || !strings.Contains(plainView(m), "poem:4: nothing has that number") {
		t.Errorf("an item none has: tab %v:\n%s", m.tab, plainView(m))
	}
	// Without a tab to have it, too.
	m = newModel(t, builder(git_util.LinearHistory), repo, aimed(Target{Item: address.Item{Num: 3}}))
	if m.notice != "poem:3: nothing has that number" {
		t.Errorf("no tabs: notice %q", m.notice)
	}
}

// brokenLinkTab is a fake tab that takes every item, and answers as reply
// says: it may panic, or say nothing.
type brokenLinkTab struct {
	linkTab
	reply func() tea.Cmd
}

func (b brokenLinkTab) Goto(address.Item) (ext.Tab, tea.Cmd, bool) { return b, b.reply(), true }

func (b brokenLinkTab) SetSize(w, h int) ext.Tab {
	b.linkTab = b.linkTab.SetSize(w, h).(linkTab)
	return b
}

// TestTargetItemUnanswered checks the screen says nothing has the item when
// a tab asked fails before it answers, or has no command to answer with.
func TestTargetItemUnanswered(t *testing.T) {
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	recover := func(_ string, fn func()) (panicked bool) {
		defer func() {
			if recover() != nil {
				panicked = true
			}
		}()
		fn()
		return false
	}
	no := func() tea.Msg { return ext.GotoMsg{} }
	for name, reply := range map[string]func() tea.Cmd{
		"panics":  func() tea.Cmd { return func() tea.Msg { panic("in Goto's command") } },
		"nil":     func() tea.Cmd { return nil },
		"batched": func() tea.Cmd { return tea.Batch(no, func() tea.Msg { panic("after") }) },
	} {
		tabs := func(m *Model) {
			*m = m.WithTabs(func(_ context.Context, tc ext.TabContext) []ext.Tab {
				return []ext.Tab{
					ext.Guard(brokenLinkTab{linkTab: linkTab{fakeTab: fakeTab{title: "Alpha"}}, reply: reply}, tc, "Alpha", recover),
					ext.Guard(linkTab{fakeTab: fakeTab{title: "Beta"}}, tc, "Beta", recover),
				}
			}, access.Viewer{})
		}
		m := newModel(t, builder(git_util.LinearHistory), repo, tabs, aimed(Target{Item: address.Item{Num: 3}}))
		if !strings.Contains(plainView(m), "poem:3: nothing has that number") {
			t.Errorf("%s: tab %v, notice %q", name, m.tab, m.notice)
		}
	}
}

// TestCopyLink checks y and Y copy the command that has what is shown,
// pinned to its commit, and say so.
func TestCopyLink(t *testing.T) {
	m := newFileTreeModel(t)
	hash := m.rev
	for _, tc := range []struct {
		keys []string
		key  string
		want string
	}{
		{nil, "y", "ssh -t example file-tree@" + hash},
		{[]string{"tab"}, "Y", "ssh example file-tree@" + hash + " --raw"},
		{[]string{"enter"}, "y", "ssh -t example file-tree@" + hash + " --path=cmd"},
	} {
		m = drive.Press(m, tc.keys...)
		var cmd tea.Cmd
		if m, cmd = m.Update(drive.Key(tc.key)); cmd == nil || m.notice != "Copied: "+tc.want {
			t.Errorf("after %q, %s: notice %q (command %v); want %q", tc.keys, tc.key, m.notice, cmd != nil, tc.want)
		}
	}
	m = drive.Press(cursorOn(t, m, "cmd/app"), "enter")
	m = drive.Press(cursorOn(t, m, "cmd/app/main.go"), "enter")
	if m, _ = m.Update(drive.Key("Y")); m.notice != "Copied: ssh example file-tree@"+hash+" --path=cmd/app/main.go --raw" {
		t.Errorf("a file: notice %q", m.notice)
	}

	m.remoteAddr = ""
	if _, cmd := m.Update(drive.Key("y")); cmd != nil {
		t.Error("y without a remote address still produced a command")
	}
}
