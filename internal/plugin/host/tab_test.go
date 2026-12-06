// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package host_test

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
	"charm.land/log/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/host"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// TestLabels checks the plugins' labels are gathered by repository, in
// the plugins' order (by name, as registered), empty ones and those of repositories not asked of dropped,
// and a plugin that panics left out.
func TestLabels(t *testing.T) {
	w := newWorld(t)
	labeller := func(l ext.Label, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Labels: func(_ context.Context, repos []metadata.Repo, v access.Viewer) map[metadata.RepoID]ext.Label {
				if panics {
					panic("oops")
				}
				if !v.Admin {
					return nil
				}
				return map[metadata.RepoID]ext.Label{repos[0].Path: l, "other.git": l, repos[1].Path: {}}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", labeller(ext.Label{Tag: "a", Note: "A"}, false)), manifest("b", labeller(ext.Label{Tag: "b"}, false)),
		manifest("c", labeller(ext.Label{}, true)))
	repos := []metadata.Repo{{Name: "x", Path: "x.git"}, {Name: "y", Path: "y.git"}}
	got := h.Labels(t.Context(), repos, access.Viewer{Admin: true})
	if len(got) != 1 || !slices.Equal(got["x.git"], []ext.Label{{Tag: "a", Note: "A"}, {Tag: "b"}}) {
		t.Errorf("labels %v", got)
	}
	if got := h.Labels(t.Context(), repos, access.Viewer{}); len(got) != 0 {
		t.Errorf("for anyone: %v", got)
	}
}

// TestSettings checks the plugins' settings are gathered in the plugins'
// order, those without choices or calls dropped, a plugin whose hook
// panics left out, and a Get or Set that panics an error.
func TestSettings(t *testing.T) {
	w := newWorld(t)
	choices := []ext.Choice{{Value: "on", Name: "On"}}
	setter := func(name string, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Settings: func(_ context.Context, repo metadata.Repo) []ext.Setting {
				if name == "" {
					panic("oops")
				}
				get := func(context.Context) (string, error) { return repo.Path, nil }
				set := func(context.Context, string) error { return nil }
				if panics {
					get = func(context.Context) (string, error) { panic("in Get") }
					set = func(context.Context, string) error { panic("in Set") }
				}
				return []ext.Setting{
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
// plugin says its labels changed (plugin.Host.Relabel), not before, and
// nothing once its context is done.
func TestRelabeled(t *testing.T) {
	w := newWorld(t)
	var given plugin.Host
	p := &fake{start: func(_ context.Context, h plugin.Host) (plugin.Hooks, error) { given = h; return plugin.Hooks{}, nil }}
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
		given.Relabel()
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

// panicking is a tab that panics in View.
type panicking struct{ ext.Tab }

func (panicking) Title() string { return "Panicking" }
func (panicking) View() string  { panic("in View") }

// TestTabsGuarded checks the plugins' tabs are guarded (see ext.Guard),
// what panics in them logged as the plugin's, and a plugin whose Tabs
// panics left out.
func TestTabsGuarded(t *testing.T) {
	w := newWorld(t)
	var logged strings.Builder
	tabs := func(panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Tabs: func(context.Context, ext.TabContext) []ext.Tab {
				if panics {
					panic("in Tabs")
				}
				return []ext.Tab{panicking{}}
			}}, nil
		}}
	}
	opts := w.options(map[string]any{"a": map[string]any{}, "b": map[string]any{}})
	opts.Logger = log.New(&logged)
	h, err := host.New([]plugin.Manifest{manifest("a", tabs(false)), manifest("b", tabs(true))}, opts)
	if err != nil {
		t.Fatal(err)
	}
	if err := h.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = h.Stop(context.Background()) })
	got := h.Tabs(t.Context(), ext.TabContext{})
	if len(got) != 1 || got[0].Title() != "Panicking" {
		t.Fatalf("tabs %v", got)
	}
	if v := got[0].View(); !strings.Contains(v, "failed") {
		t.Errorf("a tab that panicked shows %q", v)
	}
	for _, want := range []string{"plugin=a", "tab View", "plugin=b", "Tabs"} {
		if !strings.Contains(logged.String(), want) {
			t.Errorf("the log has no %q: %s", want, logged.String())
		}
	}
}

// TestExport checks the plugins are asked for an item in turn, until one
// has it; one whose hook panics fails it.
func TestExport(t *testing.T) {
	w := newWorld(t)
	exporter := func(num int, panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Export: func(_ context.Context, repo metadata.Repo, v access.Viewer, it address.Item, out io.Writer) error {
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
	if err := h.Export(t.Context(), repo, access.Viewer{Admin: true}, address.Item{Num: 2, Patch: true}, &b); err != nil || b.String() != "x:2.patch admin=true" {
		t.Errorf("2: %q, %v", b.String(), err)
	}
	if err := h.Export(t.Context(), repo, access.Viewer{}, address.Item{Num: 4}, io.Discard); !errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("4, none's: %v", err)
	}
	if err := h.Export(t.Context(), repo, access.Viewer{}, address.Item{Num: 3}, io.Discard); err == nil || errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("3, panicking: %v", err)
	}
}
