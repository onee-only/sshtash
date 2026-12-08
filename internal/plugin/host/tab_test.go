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
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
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

// section is a plugin's section, named.
type section struct{ name string }

func (s section) Init() tea.Cmd                         { return nil }
func (s section) Title() string                         { return s.name }
func (s section) SetSize(int, int) ext.Section          { return s }
func (s section) Update(tea.Msg) (ext.Section, tea.Cmd) { return s, nil }
func (s section) View() string                          { return "" }
func (s section) Hints() []keyhint.Binding              { return nil }
func (s section) Typing() bool                          { return false }

// TestSections checks the plugins' sections are made for the repository
// and gathered in the plugins' order, nil ones dropped, and a plugin
// whose hook panics left out.
func TestSections(t *testing.T) {
	w := newWorld(t)
	maker := func(name string) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Sections: func(_ context.Context, tc ext.TabContext) []ext.Section {
				if name == "" {
					panic("oops")
				}
				return []ext.Section{section{name + " of " + tc.Repo.Path}, nil}
			}}, nil
		}}
	}
	h := start(t, w, map[string]any{"a": map[string]any{}, "b": map[string]any{}, "c": map[string]any{}},
		manifest("a", maker("A")), manifest("b", maker("B")), manifest("c", maker("")))
	got := h.Sections(t.Context(), ext.TabContext{Repo: metadata.Repo{Name: "x", Path: "x.git"}})
	var names []string
	for _, s := range got {
		names = append(names, s.Title())
	}
	if !slices.Equal(names, []string{"A of x.git", "B of x.git"}) {
		t.Errorf("sections %q", names)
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

// titled is a tab with a title alone.
type titled struct{ ext.Tab }

func (titled) Title() string { return "Titled" }

// TestTabsPanic checks a plugin whose Tabs panics is left out, what
// panicked logged as the plugin's.
func TestTabsPanic(t *testing.T) {
	w := newWorld(t)
	var logged strings.Builder
	tabs := func(panics bool) *fake {
		return &fake{start: func(context.Context, plugin.Host) (plugin.Hooks, error) {
			return plugin.Hooks{Tabs: func(context.Context, ext.TabContext) []ext.Tab {
				if panics {
					panic("in Tabs")
				}
				return []ext.Tab{titled{}}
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
	if len(got) != 1 || got[0].Title() != "Titled" {
		t.Fatalf("tabs %v", got)
	}
	for _, want := range []string{"plugin=b", "Tabs"} {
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
