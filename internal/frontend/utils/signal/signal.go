// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package signal is a change views wait for, to read again what they show
// (see Signal).
package signal

import (
	"context"
	"sync"

	tea "charm.land/bubbletea/v2"
)

// Signal is a change a plugin's tabs wait for, to read again what they
// show, rather than reading it every while: what changes it, in the
// plugin's goroutines, Notifies, and every tab waiting is told at once.
// The zero Signal is ready; it is not copied once used.
//
// A tab misses no change if it waits, then reads, in the Update it is told
// in: its Init replying a message at once that it takes as a change, and
// each change's Update calling Wait again, which leaves one command
// waiting at a time.
type Signal struct {
	mu sync.Mutex
	ch chan struct{} // closed by the next Notify; nil if none waits
}

// Notify tells each Wait made before it.
func (s *Signal) Notify() {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.ch != nil {
		close(s.ch)
		s.ch = nil
	}
}

// Wait is a command replying msg after the next Notify, or nothing once
// ctx (the tab's) is done. The Notify is the next after Wait is called,
// not after the command runs.
func (s *Signal) Wait(ctx context.Context, msg tea.Msg) tea.Cmd {
	s.mu.Lock()
	if s.ch == nil {
		s.ch = make(chan struct{})
	}
	ch := s.ch
	s.mu.Unlock()
	return func() tea.Msg {
		select {
		case <-ch:
			return msg
		case <-ctx.Done():
			return nil
		}
	}
}
