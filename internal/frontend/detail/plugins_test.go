// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// pong is a fake tab's reply to itself.
type pong struct{ n int }

// fakeTab is a plugin's tab: it shows what it was told, replies to "p"
// with a pong, takes every key after "i" until enter, and asks for the
// clipboard on "y".
type fakeTab struct {
	title         string
	width, height int
	keys          []string
	pongs, revs   int
	commit        string
	typing        bool
}

func (f fakeTab) Title() string               { return f.title }
func (f fakeTab) SetSize(w, h int) plugin.Tab { f.width, f.height = w, h; return f }
func (f fakeTab) Hints() []plugin.Hint        { return []plugin.Hint{plugin.Bind("p", "ping")} }
func (f fakeTab) Typing() bool                { return f.typing }
func (f fakeTab) View() string {
	return f.title + " keys=" + strings.Join(f.keys, ",") + " pongs=" + itoa(f.pongs) + " rev=" + f.commit
}

func (f fakeTab) Update(msg tea.Msg) (plugin.Tab, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		f.keys = append(f.keys, msg.String())
		switch {
		case f.typing && msg.String() == "enter":
			f.typing = false
		case f.typing:
		case msg.String() == "i":
			f.typing = true
		case msg.String() == "p":
			n := f.pongs
			return f, tea.Batch(func() tea.Msg { return pong{n + 1} })
		case msg.String() == "y":
			return f, tea.SetClipboard("copied")
		}
	case pong:
		f.pongs = msg.n
	case plugin.RevMsg:
		f.revs++
		f.commit = msg.Commit[:7]
	}
	return f, nil
}

func itoa(n int) string { return strings.Repeat("|", n) }

// withFakeTabs has a model offer two plugin tabs, A and B.
func withFakeTabs(v plugin.Viewer, seen *plugin.TabContext) func(*Model) {
	return func(m *Model) {
		*m = m.WithTabs(func(_ context.Context, tc plugin.TabContext) []plugin.Tab {
			*seen = tc
			return []plugin.Tab{fakeTab{title: "Alpha"}, fakeTab{title: "Beta"}}
		}, v)
	}
}

// TestPluginTabs checks the plugins' tabs are offered after the screen's
// own, are told of the revision and the repository, take the keys the
// screen does not, and alone get their own replies.
func TestPluginTabs(t *testing.T) {
	var seen plugin.TabContext
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withFakeTabs(plugin.Viewer{Admin: true}, &seen))
	if seen.Repo.Name != "poem" || !seen.Viewer.Admin || !seen.Theme.Dark {
		t.Errorf("the tabs were made with %+v", seen)
	}
	bar := lineWith(m, "History")
	if !strings.Contains(bar, "History    Alpha    Beta") {
		t.Fatalf("tab bar %q", bar)
	}
	m = drive.Press(m, "tab", "tab", "tab")
	if !strings.Contains(plainView(m), "Alpha keys= pongs= rev=") {
		t.Fatalf("Alpha not shown, or not told the revision:\n%s", plainView(m))
	}
	if !strings.Contains(plainView(m), "rev="+m.rev[:7]) {
		t.Errorf("Alpha was not told the revision %s:\n%s", m.rev, plainView(m))
	}
	if !strings.Contains(lineWith(m, "ping"), "p ping") {
		t.Errorf("Alpha's hints are not shown:\n%s", plainView(m))
	}

	m = drive.Press(m, "x", "p", "p")
	if !strings.Contains(plainView(m), "Alpha keys=x,p,p pongs=||") {
		t.Errorf("keys or replies lost:\n%s", plainView(m))
	}
	// Beta was told nothing of Alpha's.
	m = drive.Press(m, "tab")
	if !strings.Contains(plainView(m), "Beta keys= pongs= rev=") {
		t.Errorf("Beta was told Alpha's:\n%s", plainView(m))
	}
	// A reply for another screen's tab is no tab's here.
	m = drive.Send(m, tabMsg{id: 1 << 60, msg: pong{9}})
	if strings.Contains(plainView(m), "pongs=|||||||||") {
		t.Error("another screen's reply was taken")
	}
	// The screen keeps its keys: b opens the picker.
	if m = drive.Press(m, "b"); !m.picker.IsOpen() {
		t.Error("b did not open the picker")
	}
}

// TestPluginTabTyping checks a tab that is typing takes every key, esc
// and q included, and its hints alone are shown.
func TestPluginTabTyping(t *testing.T) {
	var seen plugin.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(plugin.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab", "i", "q", "esc", "tab", "b")
	if m.picker.IsOpen() || m.closed {
		t.Fatal("a key went to the screen while the tab was typing")
	}
	if !strings.Contains(plainView(m), "Alpha keys=i,q,esc,tab,b") {
		t.Errorf("keys %s", plainView(m))
	}
	if hints := lineWith(m, "ping"); strings.Contains(hints, "switch") {
		t.Errorf("the screen's hints are shown while typing: %q", hints)
	}
	m = drive.Press(m, "enter", "q")
	if !m.closed {
		t.Error("q did not leave once the tab stopped typing")
	}
}

// TestPluginTabRuntime checks what a tab asks of the runtime (the
// clipboard) reaches it, rather than being taken for a reply.
func TestPluginTabRuntime(t *testing.T) {
	var seen plugin.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(plugin.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab")
	_, cmd := m.Update(drive.Key("y"))
	if cmd == nil {
		t.Fatal("no command")
	}
	var found bool
	for _, msg := range drive.Replies(cmd) {
		_, isReply := msg.(tabMsg)
		found = found || (!isReply && msg != nil)
	}
	if !found {
		t.Error("the clipboard was wrapped as the tab's reply")
	}
}
