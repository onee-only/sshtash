// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"strconv"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// pong is a fake tab's reply to itself.
type pong struct{ n int }

// fakeTab is a plugin's tab: it shows what it was told, replies to "p"
// with a pong, and to "s" with a sequence of two, takes every key after "i" until enter, and asks for the
// clipboard on "w".
type fakeTab struct {
	title         string
	width, height int
	keys          []string
	pongs, revs   int
	commit        string
	renamedTo     string // the name of the last RenamedMsg
	typing        bool
	started       bool
	nested        bool // "n" opens a view within it, esc steps out of
}

// started is a fake tab's Init reply.
type started struct{}

func (f fakeTab) Init() tea.Cmd            { return func() tea.Msg { return started{} } }
func (f fakeTab) Title() string            { return f.title }
func (f fakeTab) SetSize(w, h int) ext.Tab { f.width, f.height = w, h; return f }
func (f fakeTab) Hints() []keyhint.Binding { return []keyhint.Binding{keyhint.Bind("p", "ping")} }
func (f fakeTab) Typing() bool             { return f.typing }
func (f fakeTab) Nested() bool             { return f.nested }
func (f fakeTab) View() string {
	return f.title + " started=" + strconv.FormatBool(f.started) + " keys=" + strings.Join(f.keys, ",") + " pongs=" + itoa(f.pongs) + " rev=" + f.commit
}

func (f fakeTab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	switch msg := msg.(type) {
	case tea.KeyPressMsg:
		f.keys = append(f.keys, msg.String())
		switch {
		case f.typing && msg.String() == "enter":
			f.typing = false
		case f.typing:
		case msg.String() == "i":
			f.typing = true
		case msg.String() == "n":
			f.nested = true
		case f.nested && (msg.String() == "esc" || msg.String() == "q"):
			f.nested = false
		case msg.String() == "p":
			n := f.pongs
			return f, tea.Batch(func() tea.Msg { return pong{n + 1} })
		case msg.String() == "w":
			return f, tea.SetClipboard("copied")
		case msg.String() == "s":
			n := f.pongs
			return f, tea.Sequence(func() tea.Msg { return pong{n + 1} }, func() tea.Msg { return pong{n + 2} })
		}
	case tea.PasteMsg:
		f.keys = append(f.keys, "paste:"+msg.Content)
	case started:
		f.started = true
	case pong:
		f.pongs = msg.n
	case ext.RevMsg:
		f.revs++
		f.commit = msg.Commit[:7]
	case ext.RenamedMsg:
		f.renamedTo = msg.Repo.Name
	}
	return f, nil
}

func itoa(n int) string { return strings.Repeat("|", n) }

// withFakeTabs has a model offer two plugin tabs, A and B.
func withFakeTabs(v access.Viewer, seen *ext.TabContext) func(*Model) {
	return func(m *Model) {
		*m = m.WithTabs(func(_ context.Context, tc ext.TabContext) []ext.Tab {
			*seen = tc
			return []ext.Tab{fakeTab{title: "Alpha"}, fakeTab{title: "Beta"}}
		}, v)
	}
}

// sizedTab is a fake tab that counts the times it is sized.
type sizedTab struct {
	fakeTab
	sized *int
}

func (s sizedTab) SetSize(w, h int) ext.Tab {
	*s.sized++
	s.fakeTab = s.fakeTab.SetSize(w, h).(fakeTab)
	return s
}

func (s sizedTab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	t, cmd := s.fakeTab.Update(msg)
	s.fakeTab = t.(fakeTab)
	return s, cmd
}

// TestSizedOnlyOnResize checks the components are sized as their size
// changes, and not on every message.
func TestSizedOnlyOnResize(t *testing.T) {
	sized := 0
	m := newModel(t, builder(git_util.FileTree), metadata.Repo{Name: "r", Path: "repo"}, func(m *Model) {
		*m = m.WithTabs(func(context.Context, ext.TabContext) []ext.Tab {
			return []ext.Tab{sizedTab{fakeTab{title: "A"}, &sized}}
		}, access.Viewer{})
	})
	m = switchTo(m, tabCode)
	sized = 0
	if m = drive.Press(m, "j", "j", "k"); sized != 0 {
		t.Errorf("keys sized the tab %d times", sized)
	}
	if m = drive.Send(m, tea.WindowSizeMsg{Width: 120, Height: 30}); sized != 1 {
		t.Errorf("a resize sized the tab %d times, want once", sized)
	}
	if drive.Send(m, tea.WindowSizeMsg{Width: 120, Height: 31}); sized != 2 {
		t.Errorf("a resize of the height sized the tab %d times in all, want twice", sized)
	}
}

// TestPluginTabs checks the plugins' tabs are offered after the screen's
// own, are told of the revision and the repository, take the keys the
// screen does not, and alone get their own replies.
func TestPluginTabs(t *testing.T) {
	var seen ext.TabContext
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withFakeTabs(access.Viewer{Admin: true}, &seen))
	if seen.Repo.Name != "poem" || !seen.Viewer.Admin || !seen.Theme.Dark {
		t.Errorf("the tabs were made with %+v", seen)
	}
	bar := lineWith(m, "History")
	if !strings.Contains(bar, "History    Alpha    Beta") {
		t.Fatalf("tab bar %q", bar)
	}
	m = drive.Press(m, "tab", "tab", "tab")
	if !strings.Contains(plainView(m), "Alpha started=true keys= pongs= rev=") {
		t.Fatalf("Alpha not shown, or not told the revision:\n%s", plainView(m))
	}
	if !strings.Contains(plainView(m), "rev="+m.rev[:7]) {
		t.Errorf("Alpha was not told the revision %s:\n%s", m.rev, plainView(m))
	}
	if !strings.Contains(lineWith(m, "ping"), "p ping") {
		t.Errorf("Alpha's hints are not shown:\n%s", plainView(m))
	}

	m = drive.Press(m, "x", "p", "p")
	if !strings.Contains(plainView(m), "Alpha started=true keys=x,p,p pongs=||") {
		t.Errorf("keys or replies lost:\n%s", plainView(m))
	}
	m = drive.Press(m, "s")
	if !strings.Contains(plainView(m), "keys=x,p,p,s pongs=||||") {
		t.Errorf("a sequence's replies lost:\n%s", plainView(m))
	}
	// Beta was told nothing of Alpha's.
	m = drive.Press(m, "tab")
	if !strings.Contains(plainView(m), "Beta started=true keys= pongs= rev=") {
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
	var seen ext.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(access.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab", "i", "q", "esc", "tab", "b")
	if m.picker.IsOpen() || m.closed {
		t.Fatal("a key went to the screen while the tab was typing")
	}
	if !strings.Contains(plainView(m), "Alpha started=true keys=i,q,esc,tab,b") {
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

// TestPluginTabNested checks a tab with a view open within it takes esc
// and q, to step out of it, and the screen has them again once it has.
func TestPluginTabNested(t *testing.T) {
	var seen ext.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(access.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab", "n", "esc", "n", "q")
	if m.closed {
		t.Fatal("esc or q left the screen while the tab was nested")
	}
	if !strings.Contains(plainView(m), "keys=n,esc,n,q") {
		t.Errorf("keys %s", plainView(m))
	}
	if m = drive.Press(m, "q"); !m.closed {
		t.Error("q did not leave once the tab stepped out")
	}
}

// TestPluginTabRuntime checks what a tab asks of the runtime (the
// clipboard) reaches it, rather than being taken for a reply.
func TestPluginTabRuntime(t *testing.T) {
	var seen ext.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(access.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab")
	_, cmd := m.Update(drive.Key("w"))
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

// TestPluginTabsEmpty checks an empty repository offers the plugins' tabs
// too, started, taking their keys, though no revision is told them.
func TestPluginTabsEmpty(t *testing.T) {
	var seen ext.TabContext
	m := newModel(t, func(fs billy.Filesystem) error { return git_util.InitBareRepo(fs, "repo") },
		metadata.Repo{Name: "empty", Path: "repo"}, withFakeTabs(access.Viewer{Admin: true}, &seen))
	if bar := lineWith(m, "Alpha"); !strings.Contains(bar, "Beta") {
		t.Fatalf("no plugin tabs:\n%s", plainView(m))
	}
	m = drive.Press(m, "tab", "x")
	if !strings.Contains(plainView(m), "Alpha started=true keys=x pongs= rev=") {
		t.Errorf("Alpha not shown, or its key lost:\n%s", plainView(m))
	}
	if !strings.Contains(lineWith(m, "ping"), "tab switch") {
		t.Errorf("hints: %q", lineWith(m, "ping"))
	}
}

// TestPluginNotes checks the plugins' notes are shown by the repository's
// name, asked for anew when the plugins say they changed.
func TestPluginNotes(t *testing.T) {
	note := "Mirror of https://example.com/x.git"
	var asked int
	var seen access.Viewer
	labels := func(_ context.Context, repos []metadata.Repo, v access.Viewer) map[string][]ext.Label {
		asked++
		seen = v
		return map[string][]ext.Label{repos[0].Path: {{Tag: "mirror", Note: note}, {Tag: "only-a-tag"}}}
	}
	waits := 0
	relabeled := func(context.Context, tea.Msg) tea.Cmd { // no change comes, but what is sent
		waits++
		return func() tea.Msg { return nil }
	}
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, func(m *Model) {
		*m = m.WithLabels(labels, relabeled, access.Viewer{Admin: true})
	})
	if line := lineWith(m, "poem"); !strings.Contains(line, note) || strings.Contains(line, "only-a-tag") || asked != 1 || !seen.Admin {
		t.Errorf("header %q, asked %d for %+v", line, asked, seen)
	}
	note = "Mirror of elsewhere"
	m = drive.Send(m, relabeledMsg{})
	if line := lineWith(m, "poem"); !strings.Contains(line, note) || asked != 2 || waits != 2 {
		t.Errorf("relabelled: %q, asked %d, waited %d times", line, asked, waits)
	}
}

// TestPluginTabPaste checks what is pasted goes to the plugin tab shown,
// while it is typing, and to it alone; and not at all when it is not.
func TestPluginTabPaste(t *testing.T) {
	var seen ext.TabContext
	m := newModel(t, builder(git_util.LinearHistory), metadata.Repo{Name: "poem", Path: "repo"}, withFakeTabs(access.Viewer{}, &seen))
	m = drive.Press(m, "tab", "tab", "tab")
	m = drive.Send(m, tea.PasteMsg{Content: "ignored"})
	m = drive.Press(m, "i")
	m = drive.Send(m, tea.PasteMsg{Content: "https://example.com/x.git"})
	if v := plainView(m); !strings.Contains(v, "keys=i,paste:https://example.com/x.git ") {
		t.Errorf("the paste did not reach the typing tab, or one not typing took it:\n%s", v)
	}
	m = drive.Press(m, "enter", "tab")
	if v := plainView(m); !strings.Contains(v, "Beta started=true keys= ") {
		t.Errorf("Beta was given the paste:\n%s", v)
	}
}

// TestPluginTabNoInput checks what a plugin tab's command replies that is
// input to the program, or ends it, comes back to the tab as its reply,
// not to the runtime: a tab cannot press keys, paste, or quit for the
// user. A clipboard to set is the runtime's.
func TestPluginTabNoInput(t *testing.T) {
	for _, cmd := range []tea.Cmd{
		tea.Quit, tea.Interrupt, tea.Suspend,
		func() tea.Msg { return tea.KeyPressMsg{Code: 'd', Text: "d"} },
		func() tea.Msg { return tea.PasteMsg{Content: "x"} },
		tea.Raw("\x1b[2J"),
	} {
		msg := wrapTab(7, cmd)()
		if got, ok := msg.(tabMsg); !ok || got.id != 7 {
			t.Errorf("%T: passed on as %T", cmd(), msg)
		}
	}
	if _, ok := wrapTab(7, tea.SetClipboard("x"))().(tabMsg); ok {
		t.Error("a clipboard to set was kept from the runtime")
	}
}

// hiddenTab is a fake tab an address can open, hidden while *hidden.
type hiddenTab struct {
	linkTab
	hidden *bool
}

func (h hiddenTab) Hidden() bool { return *h.hidden }

func (h hiddenTab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	t, cmd := h.linkTab.Update(msg)
	h.linkTab = t.(linkTab)
	return h, cmd
}

func (h hiddenTab) Goto(it address.Item) (ext.Tab, tea.Cmd, bool) {
	t, cmd, ok := h.linkTab.Goto(it)
	h.linkTab = t.(linkTab)
	return h, cmd, ok
}

func (h hiddenTab) SetSize(w, ht int) ext.Tab {
	h.linkTab = h.linkTab.SetSize(w, ht).(linkTab)
	return h
}

// TestPluginTabHidden checks a tab hidden is not in the tab bar, nor
// moved to, nor opened by an address; and that the screen showing a tab
// as it is hidden shows the one before it, not Manage.
func TestPluginTabHidden(t *testing.T) {
	alpha, beta := false, true
	tabs := func(m *Model) {
		*m = m.WithTabs(func(context.Context, ext.TabContext) []ext.Tab {
			return []ext.Tab{
				hiddenTab{linkTab{fakeTab: fakeTab{title: "Alpha"}}, &alpha},
				hiddenTab{linkTab{fakeTab: fakeTab{title: "Beta"}, has: true}, &beta},
			}
		}, access.Viewer{})
	}
	repo := metadata.Repo{Name: "poem", Path: "repo"}
	m := newModel(t, builder(git_util.LinearHistory), repo, withEditor(&fakeEditor{}), tabs, aimed(Target{Item: address.Item{Num: 3}}))
	if bar := lineWith(m, "History"); !strings.Contains(bar, "History    Alpha") || strings.Contains(bar, "Beta") {
		t.Errorf("tab bar %q", bar)
	}
	if m.tab == tabPlugin+1 || m.notice != "poem:3: nothing has that number" {
		t.Errorf("opened by an address: tab %v, notice %q", m.tab, m.notice)
	}
	if m = drive.Press(m, "tab", "tab", "tab", "tab"); m.tab != tabManage {
		t.Errorf("tab past Alpha: %v", m.tab)
	}
	m = drive.Press(m, "tab")

	beta = false
	m = drive.Press(m, "shift+tab", "shift+tab")
	if m.tab != tabPlugin+1 || !strings.Contains(lineWith(m, "History"), "Alpha    Beta") {
		t.Fatalf("shown again: tab %v, bar %q", m.tab, lineWith(m, "History"))
	}
	beta = true
	if m = drive.Send(m, pong{}); m.tab != tabPlugin {
		t.Errorf("Beta hidden as it is shown: tab %v", m.tab)
	}
	alpha = true
	if m = drive.Send(m, pong{}); m.tab != tabHistory {
		t.Errorf("Alpha hidden as it is shown: tab %v", m.tab)
	}
}
