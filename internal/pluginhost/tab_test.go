// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pluginhost_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"slices"
	"strings"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// TestLabels checks the plugins' labels are gathered by repository, in
// the plugins' order (by name, as registered), empty ones and those of repositories not asked of dropped,
// and a plugin that panics left out.
func TestLabels(t *testing.T) {
	w := newWorld(t)
	labeller := func(l tui.Label, panics bool) *fake {
		return &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Labels: func(_ context.Context, repos []api.Repo, v api.Viewer) map[api.RepoID]tui.Label {
				if panics {
					panic("oops")
				}
				if !v.Admin {
					return nil
				}
				return map[api.RepoID]tui.Label{repos[0].Path: l, "other.git": l, repos[1].Path: {}}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", labeller(tui.Label{Tag: "a", Note: "A"}, false)), manifest("b", labeller(tui.Label{Tag: "b"}, false)),
		manifest("c", labeller(tui.Label{}, true)))
	repos := []metadata.Repo{{Name: "x", Path: "x.git"}, {Name: "y", Path: "y.git"}}
	got := h.Labels(t.Context(), repos, api.Viewer{Admin: true})
	if len(got) != 1 || !slices.Equal(got["x.git"], []tui.Label{{Tag: "a", Note: "A"}, {Tag: "b"}}) {
		t.Errorf("labels %v", got)
	}
	if got := h.Labels(t.Context(), repos, api.Viewer{}); len(got) != 0 {
		t.Errorf("for anyone: %v", got)
	}
}

// TestSettings checks the plugins' settings are gathered in the plugins'
// order, those without choices or calls dropped, a plugin whose hook
// panics left out, and a Get or Set that panics an error.
func TestSettings(t *testing.T) {
	w := newWorld(t)
	choices := []tui.Choice{{Value: "on", Name: "On"}}
	setter := func(name string, panics bool) *fake {
		return &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Settings: func(_ context.Context, repo api.Repo) []tui.Setting {
				if name == "" {
					panic("oops")
				}
				get := func(context.Context) (string, error) { return repo.Path, nil }
				set := func(context.Context, string) error { return nil }
				if panics {
					get = func(context.Context) (string, error) { panic("in Get") }
					set = func(context.Context, string) error { panic("in Set") }
				}
				return []tui.Setting{
					{Name: name, Choices: choices, Get: get, Set: set},
					{Name: "no choices", Get: get, Set: set},
					{Name: "no calls", Choices: choices},
				}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", setter("A", false)), manifest("b", setter("B", true)), manifest("c", setter("", false)))
	got := h.Settings(t.Context(), metadata.Repo{Name: "x", Path: "x.git"})
	if len(got) != 2 || got[0].Name != "A" || got[1].Name != "B" {
		t.Fatalf("settings %+v", got)
	}
	if v, err := got[0].Get(t.Context()); v != "x.git" || err != nil {
		t.Errorf("A's Get: %q %v", v, err)
	}
	if _, err := got[1].Get(t.Context()); err == nil {
		t.Error("a Get that panicked did not fail")
	}
	if err := got[1].Set(t.Context(), "on"); err == nil {
		t.Error("a Set that panicked did not fail")
	}
}

// TestRelabeled checks Relabeled is a command replying its message once a
// plugin says its labels changed (api.Host.Relabel), not before, and
// nothing once its context is done.
func TestRelabeled(t *testing.T) {
	w := newWorld(t)
	var host api.Host
	p := &fake{start: func(_ context.Context, h api.Host) (plugin.Hooks, error) { host = h; return plugin.Hooks{}, nil }}
	h := start(t, w, map[string]any{"a": map[string]any{}}, manifest("a", p))

	synctest.Test(t, func(t *testing.T) {
		replied := func(cmd tea.Cmd) (tea.Msg, bool) {
			out := make(chan tea.Msg, 1)
			go func() { out <- cmd() }()
			synctest.Wait()
			select {
			case msg := <-out:
				return msg, true
			default:
				return nil, false
			}
		}
		cmd := h.Relabeled(t.Context(), "relabel")
		if _, ok := replied(cmd); ok {
			t.Fatal("replied before Relabel")
		}
		host.Relabel()
		if msg, ok := replied(cmd); !ok || msg != "relabel" {
			t.Errorf("after Relabel: %v %v", msg, ok)
		}

		ctx, cancel := context.WithCancel(t.Context())
		cmd = h.Relabeled(ctx, "relabel")
		cancel()
		if msg, ok := replied(cmd); !ok || msg != nil {
			t.Errorf("after its context: %v %v", msg, ok)
		}
	})
}

// panicky is a tab that panics: in Update on "u", in View once "v" was
// pressed, and in a command of a batch on "c".
type panicky struct{ view bool }

func (p panicky) Init() tea.Cmd            { return nil }
func (p panicky) Title() string            { return "Panicky" }
func (p panicky) SetSize(int, int) tui.Tab { return p }
func (p panicky) Hints() []tui.Hint        { return []tui.Hint{tui.Bind("u", "panic")} }
func (p panicky) Typing() bool             { return false }
func (p panicky) View() string {
	if p.view {
		panic("in View")
	}
	return "fine"
}

func (p panicky) Update(msg tea.Msg) (tui.Tab, tea.Cmd) {
	k, _ := msg.(tea.KeyPressMsg)
	switch k.String() {
	case "u":
		panic("in Update")
	case "v":
		p.view = true
	case "c":
		return p, tea.Batch(func() tea.Msg { return "ok" }, func() tea.Msg { panic("in a command") })
	}
	return p, nil
}

// TestTabPanics checks a tab that panics, in a method or a command,
// fails: it says so, and is called no more.
func TestTabPanics(t *testing.T) {
	w := newWorld(t)
	tabs := &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Tabs: func(context.Context, tui.TabContext) []tui.Tab { return []tui.Tab{panicky{}} }}, nil
	}}
	h := start(t, w, map[string]any{"p": map[string]any{}}, manifest("p", tabs))
	failed := func(tab tui.Tab) bool {
		return strings.Contains(tab.View(), "failed") && len(tab.Hints()) == 0
	}
	key := func(k rune) tea.Msg { return tea.KeyPressMsg{Code: k, Text: string(k)} }

	for _, k := range []rune{'u', 'v'} {
		tab := h.Tabs(t.Context(), tui.TabContext{})[0]
		if tab.Title() != "Panicky" || tab.View() != "fine" {
			t.Fatalf("%q: %s", tab.Title(), tab.View())
		}
		tab, _ = tab.Update(key(k))
		if !failed(tab) {
			t.Errorf("after %c: %q", k, tab.View())
		}
	}

	tab := h.Tabs(t.Context(), tui.TabContext{})[0]
	tab, cmd := tab.Update(key('c'))
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("the batch: %T", cmd())
	}
	if msg := batch[0](); msg != "ok" {
		t.Errorf("a command that returns: %v", msg)
	}
	if failed(tab) {
		t.Fatal("failed before its command panicked")
	}
	tab, _ = tab.Update(batch[1]())
	if !failed(tab) {
		t.Errorf("after a command panicked: %q", tab.View())
	}
}

// linked is a tab an address opens: it has item 1, and panics in Goto on
// item 2.
type linked struct {
	panicky
	shown api.Item
}

func (l linked) Goto(it api.Item) (tui.Tab, tea.Cmd, bool) {
	switch it.Num {
	case 1:
		l.shown = it
		return l, func() tea.Msg { return tui.GotoMsg{Found: true} }, true
	case 2:
		panic("in Goto")
	}
	return l, nil, false
}

func (l linked) Link() api.Item { return l.shown }

// TestLinkerGuarded checks a guarded tab is a Linker whether it is or not:
// one that is not has no items; one that is is asked, a panic in it a tab
// failed with nothing.
func TestLinkerGuarded(t *testing.T) {
	w := newWorld(t)
	tabs := &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
		return plugin.Hooks{Tabs: func(context.Context, tui.TabContext) []tui.Tab { return []tui.Tab{panicky{}, linked{}} }}, nil
	}}
	h := start(t, w, map[string]any{"p": map[string]any{}}, manifest("p", tabs))
	got := h.Tabs(t.Context(), tui.TabContext{})
	plain, link := got[0].(tui.Linker), got[1].(tui.Linker)
	if _, cmd, ok := plain.Goto(api.Item{Num: 1}); ok || cmd != nil || plain.Link() != (api.Item{}) {
		t.Error("a tab that is no Linker took an item")
	}
	tab, cmd, ok := link.Goto(api.Item{Num: 1})
	if !ok || cmd() != (tui.GotoMsg{Found: true}) || tab.(tui.Linker).Link() != (api.Item{Num: 1}) {
		t.Errorf("Goto(1): %v, link %v", ok, tab.(tui.Linker).Link())
	}
	if _, _, ok := link.Goto(api.Item{Num: 4}); ok {
		t.Error("Goto(4) taken")
	}
	if tab, _, ok := link.Goto(api.Item{Num: 2}); ok || !strings.Contains(tab.View(), "failed") {
		t.Errorf("a Goto that panicked: %v, %q", ok, tab.View())
	}
}

// TestExport checks the plugins are asked for an item in turn, until one
// has it; one whose hook panics fails it.
func TestExport(t *testing.T) {
	w := newWorld(t)
	exporter := func(num int, panics bool) *fake {
		return &fake{start: func(context.Context, api.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Export: func(_ context.Context, repo api.Repo, v api.Viewer, it api.Item, out io.Writer) error {
				switch {
				case panics && it.Num == num:
					panic("oops")
				case it.Num != num:
					return plugin.ErrNotMine
				}
				_, err := fmt.Fprintf(out, "%s:%s admin=%v", repo.Name, it, v.Admin)
				return err
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", exporter(1, false)), manifest("b", exporter(2, false)), manifest("c", exporter(3, true)))
	repo := metadata.Repo{Name: "x", Path: "x.git"}
	var b strings.Builder
	if err := h.Export(t.Context(), repo, api.Viewer{Admin: true}, api.Item{Num: 2, Patch: true}, &b); err != nil || b.String() != "x:2.patch admin=true" {
		t.Errorf("2: %q, %v", b.String(), err)
	}
	if err := h.Export(t.Context(), repo, api.Viewer{}, api.Item{Num: 4}, io.Discard); !errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("4, none's: %v", err)
	}
	if err := h.Export(t.Context(), repo, api.Viewer{}, api.Item{Num: 3}, io.Discard); err == nil || errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("3, panicking: %v", err)
	}
}
