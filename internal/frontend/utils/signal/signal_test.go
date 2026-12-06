// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package signal_test

import (
	"context"
	"testing"
	"testing/synctest"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/signal"
)

// replied is what cmd replies, run in a goroutine of its own, once it
// either has or waits on nothing but what is to come; within a synctest
// bubble.
func replied(cmd tea.Cmd) (tea.Msg, bool) {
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

// TestSignal checks a Wait is told of the next Notify after it was made,
// even before its command runs, and not of one before it; and replies
// nothing once its context is done.
func TestSignal(t *testing.T) {
	synctest.Test(t, func(t *testing.T) {
		var s signal.Signal
		s.Notify() // none waits: no one is told
		early := s.Wait(t.Context(), "changed")
		if _, ok := replied(early); ok {
			t.Fatal("told of a Notify before it")
		}
		late := s.Wait(t.Context(), "changed")
		s.Notify()
		for _, cmd := range []tea.Cmd{early, late} {
			if msg, ok := replied(cmd); !ok || msg != "changed" {
				t.Errorf("after Notify: %v %v", msg, ok)
			}
		}
		ctx, cancel := context.WithCancel(t.Context())
		cmd := s.Wait(ctx, "changed")
		cancel()
		if msg, ok := replied(cmd); !ok || msg != nil {
			t.Errorf("after its context: %v %v", msg, ok)
		}
	})
}
