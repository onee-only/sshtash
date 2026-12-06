// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package teacmd_test

import (
	"fmt"
	"reflect"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
)

type reply struct{}

func none() tea.Msg { return nil }

// TestRuntime checks what the runtime is passed is a batch, a sequence, a
// clipboard to set and the like, and no input, no quitting, nothing raw.
func TestRuntime(t *testing.T) {
	for _, c := range []struct {
		msg  tea.Msg
		want bool
	}{
		{tea.BatchMsg{none}, true},
		{tea.Sequence(none, none)(), true},
		{tea.SetClipboard("x")(), true},
		{tea.SetPrimaryClipboard("x")(), true},
		{tea.RequestWindowSize(), true},

		{tea.KeyPressMsg{Code: 'q', Text: "q"}, false},
		{tea.PasteMsg{Content: "x"}, false},
		{tea.WindowSizeMsg{Width: 1, Height: 1}, false},
		{tea.Quit(), false},
		{tea.Interrupt(), false},
		{tea.Suspend(), false},
		{tea.Raw("\x1b]52;c;eA==\x07")(), false},
		{tea.ClearScreen(), false},
		{tea.Println("x")(), false}, // nothing in the alternate screen
		{tea.ReadClipboard(), false},
		{reply{}, false},
		{nil, false},
	} {
		if got := teacmd.Runtime(c.msg); got != c.want {
			t.Errorf("Runtime(%T) = %v, want %v", c.msg, got, c.want)
		}
	}
}

// TestLeaves checks every command of batches and sequences is run through
// run, which keep their kind.
func TestLeaves(t *testing.T) {
	var ran []string
	named := func(s string) tea.Cmd { return func() tea.Msg { return s } }
	cmd := teacmd.Leaves(tea.Batch(named("a"), tea.Sequence(named("b"), named("c"))), func(c tea.Cmd) tea.Msg {
		msg := c()
		if s, ok := msg.(string); ok {
			ran = append(ran, s)
			return "ran " + s
		}
		return msg
	})
	var walk func(tea.Msg) []string
	walk = func(msg tea.Msg) []string {
		switch m := msg.(type) {
		case tea.BatchMsg:
			var out []string
			for _, c := range m {
				out = append(out, walk(c())...)
			}
			return out
		case string:
			return []string{m}
		}
		if v := reflect.ValueOf(msg); teacmd.Runtime(msg) && v.Kind() == reflect.Slice { // a sequence
			var out []string
			for i := range v.Len() {
				c, _ := v.Index(i).Interface().(tea.Cmd)
				out = append(out, walk(c())...)
			}
			return out
		}
		return []string{fmt.Sprint(msg)}
	}
	got := fmt.Sprint(walk(cmd()))
	if got != "[ran a ran b ran c]" || len(ran) != 3 {
		t.Errorf("Leaves gave %s, ran %v", got, ran)
	}
}
