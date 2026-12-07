// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package tui

import (
	"context"
	"runtime/debug"
	"sync"

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/teacmd"
)

// recoverModel ends a TUI program that panics, in a method of its model or
// in a command, the screens' and the plugins' tabs' alike: the session
// ends, not the server, the panic logged, and the client told (see
// Notice). Bubble Tea would end it too, but print the panic on the
// server's standard error, past its log.
type recoverModel struct {
	tea.Model
	ctx    context.Context // the session's: the wait for a failure stops with it
	failed *failure
}

// failure is a TUI program's panic, once it has one.
type failure struct {
	once sync.Once
	ch   chan struct{} // closed as it fails
}

// failedMsg ends a program that has failed.
type failedMsg struct{}

// withRecover wraps m to end once it panics, setting failed. It waits for
// a panic in View, which cannot end it, for as long as ctx, the
// session's, lasts.
func withRecover(ctx context.Context, m tea.Model, failed *failure) recoverModel {
	return recoverModel{
		Model:  m,
		ctx:    ctx,
		failed: failed,
	}
}

func newFailure() *failure { return &failure{ch: make(chan struct{})} }

// fail logs the panic v, in what, the first; and has the program end.
func (f *failure) fail(what string, v any) {
	f.once.Do(func() {
		log.Error("TUI panicked", "in", what, "panic", v, "stack", string(debug.Stack()))
		close(f.ch)
	})
}

// Failed reports whether the program panicked.
func (f *failure) Failed() bool {
	select {
	case <-f.ch:
		return true
	default:
		return false
	}
}

func (m recoverModel) Init() (cmd tea.Cmd) {
	defer m.caught("Init", &cmd)
	return tea.Batch(m.guard(m.Model.Init()), m.waitFailure())
}

func (m recoverModel) Update(msg tea.Msg) (out tea.Model, cmd tea.Cmd) {
	out = m
	if _, ok := msg.(failedMsg); ok || m.failed.Failed() {
		return m, tea.Quit
	}
	defer m.caught("Update", &cmd)
	var c tea.Cmd
	m.Model, c = m.Model.Update(msg)
	return m, m.guard(c)
}

func (m recoverModel) View() (v tea.View) {
	defer func() {
		if r := recover(); r != nil {
			m.failed.fail("View", r)
			v = tea.NewView("")
		}
	}()
	return m.Model.View()
}

// caught, deferred, has a panic in what end the program, cmd quitting.
func (m recoverModel) caught(what string, cmd *tea.Cmd) {
	if r := recover(); r != nil {
		m.failed.fail(what, r)
		*cmd = tea.Quit
	}
}

// guard is cmd, a panic in each command of it ending the program.
func (m recoverModel) guard(cmd tea.Cmd) tea.Cmd {
	f := m.failed
	return teacmd.Leaves(cmd, func(c tea.Cmd) (msg tea.Msg) {
		defer func() {
			if r := recover(); r != nil {
				f.fail("a command", r)
				msg = failedMsg{}
			}
		}()
		return c()
	})
}

// waitFailure replies failedMsg once the program fails, as in View;
// nothing once ctx is done.
func (m recoverModel) waitFailure() tea.Cmd {
	ctx, ch := m.ctx, m.failed.ch
	return func() tea.Msg {
		select {
		case <-ch:
			return failedMsg{}
		case <-ctx.Done():
			return nil
		}
	}
}
