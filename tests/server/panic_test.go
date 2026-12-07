// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"context"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/server"
)

// boomTab is a plugin's tab whose View panics.
type boomTab struct{}

func (boomTab) Init() tea.Cmd                       { return nil }
func (boomTab) Title() string                       { return "Boom" }
func (b boomTab) SetSize(int, int) ext.Tab          { return b }
func (b boomTab) Update(tea.Msg) (ext.Tab, tea.Cmd) { return b, nil }
func (boomTab) View() string                        { panic("in View") }
func (boomTab) Hints() []keyhint.Binding            { return nil }
func (boomTab) Typing() bool                        { return false }

// booming is server.Plugins with a boomTab on every repository's screen.
type booming struct{ *refusing }

func (booming) Tabs(context.Context, ext.TabContext) []ext.Tab { return []ext.Tab{boomTab{}} }

// TestPanicEndsSession checks a TUI that panics, a plugin's tab drawn, say,
// ends its session alone, the terminal given back, and the client told
// why; the server serves on.
func TestPanicEndsSession(t *testing.T) {
	f := startWith(t, func(o *server.Options) { o.Plugins = booming{&refusing{}} })
	sess, _ := f.session(t)
	term := startCommand(t, sess, "tagged")
	term.waitFor(t, shows("History    Boom"))
	term.press(t, "\t\t\t")
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	<-term.done
	if term.vt.IsAltScreen() {
		t.Error("the terminal was left in the alternate screen")
	}
	if raw := term.raw(); !strings.Contains(raw, "sshtash: closed on an error, which the server's log has\r\n") {
		t.Errorf("the client was not told why: %q", raw[max(0, len(raw)-200):])
	}

	sess, _ = f.session(t)
	term = startCommand(t, sess, "tagged")
	term.waitFor(t, shows("History    Boom"))
}
