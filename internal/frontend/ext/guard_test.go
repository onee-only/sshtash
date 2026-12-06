// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package ext_test

import (
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// panicky is a tab that panics: in Update on "u", in View once "v" was
// pressed, and in a command of a batch on "c".
type panicky struct{ view bool }

func (p panicky) Init() tea.Cmd            { return nil }
func (p panicky) Title() string            { return "Panicky" }
func (p panicky) SetSize(int, int) ext.Tab { return p }
func (p panicky) Hints() []keyhint.Binding { return []keyhint.Binding{keyhint.Bind("u", "panic")} }
func (p panicky) Typing() bool             { return false }
func (p panicky) View() string {
	if p.view {
		panic("in View")
	}
	return "fine"
}

func (p panicky) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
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

// linked is a tab an address opens: it has item 1, and panics in Goto on
// item 2.
type linked struct {
	panicky
	shown address.Item
}

func (l linked) Goto(it address.Item) (ext.Tab, tea.Cmd, bool) {
	switch it.Num {
	case 1:
		l.shown = it
		return l, func() tea.Msg { return ext.GotoMsg{Found: true} }, true
	case 2:
		panic("in Goto")
	}
	return l, nil, false
}

func (l linked) Link() address.Item { return l.shown }

// recovering is a Recover, and what it recovered from.
type recovering struct{ panicked []string }

func (r *recovering) recover(what string, fn func()) (panicked bool) {
	defer func() {
		if v := recover(); v != nil {
			r.panicked = append(r.panicked, what)
			panicked = true
		}
	}()
	fn()
	return false
}

// TestGuard checks a tab that panics, in a method or a command, fails: it
// says so, and is called no more, what panicked recovered from.
func TestGuard(t *testing.T) {
	failed := func(tab ext.Tab) bool {
		return strings.Contains(tab.View(), "failed") && len(tab.Hints()) == 0
	}
	key := func(k rune) tea.Msg { return tea.KeyPressMsg{Code: k, Text: string(k)} }

	for k, what := range map[rune]string{'u': "tab Update", 'v': "tab View"} {
		var r recovering
		tab := ext.Guard(panicky{}, ext.TabContext{}, "p", r.recover)
		if tab.Title() != "Panicky" || tab.View() != "fine" {
			t.Fatalf("%q: %s", tab.Title(), tab.View())
		}
		tab, _ = tab.Update(key(k))
		if !failed(tab) {
			t.Errorf("after %c: %q", k, tab.View())
		}
		if !slices.Equal(r.panicked, []string{what}) {
			t.Errorf("after %c, recovered from %v", k, r.panicked)
		}
	}

	var r recovering
	tab := ext.Guard(panicky{}, ext.TabContext{}, "p", r.recover)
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

// titled is a tab whose Title panics.
type titled struct{ panicky }

func (titled) Title() string { panic("in Title") }

// TestGuardTitle checks a tab whose Title panics is titled as Guard is
// told, and has failed.
func TestGuardTitle(t *testing.T) {
	var r recovering
	tab := ext.Guard(titled{}, ext.TabContext{}, "p", r.recover)
	if tab.Title() != "p" || !strings.Contains(tab.View(), "failed") {
		t.Errorf("%q: %q", tab.Title(), tab.View())
	}
}

// TestGuardLinker checks a guarded tab is a Linker whether it is or not:
// one that is not has no items; one that is is asked, a panic in it a tab
// failed with nothing.
func TestGuardLinker(t *testing.T) {
	var r recovering
	plain := ext.Guard(panicky{}, ext.TabContext{}, "p", r.recover).(ext.Linker)
	link := ext.Guard(linked{}, ext.TabContext{}, "p", r.recover).(ext.Linker)
	if _, cmd, ok := plain.Goto(address.Item{Num: 1}); ok || cmd != nil || plain.Link() != (address.Item{}) {
		t.Error("a tab that is no Linker took an item")
	}
	tab, cmd, ok := link.Goto(address.Item{Num: 1})
	if !ok || cmd() != (ext.GotoMsg{Found: true}) || tab.(ext.Linker).Link() != (address.Item{Num: 1}) {
		t.Errorf("Goto(1): %v, link %v", ok, tab.(ext.Linker).Link())
	}
	if _, _, ok := link.Goto(address.Item{Num: 4}); ok {
		t.Error("Goto(4) taken")
	}
	if tab, _, ok := link.Goto(address.Item{Num: 2}); ok || !strings.Contains(tab.View(), "failed") {
		t.Errorf("a Goto that panicked: %v, %q", ok, tab.View())
	}
}
