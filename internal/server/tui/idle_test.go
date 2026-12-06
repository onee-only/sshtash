// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package tui

import (
	"context"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// TestCheckIdleStops checks the idle check gives up once the session is
// done, rather than wait for all of its time.
func TestCheckIdleStops(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	got := make(chan tea.Msg, 1)
	go func() { got <- checkIdle(ctx, time.Hour)() }()
	cancel()
	select {
	case msg := <-got:
		if msg != nil {
			t.Errorf("checked anyway: %v", msg)
		}
	case <-time.After(2 * time.Second):
		t.Fatal("the check went on waiting")
	}
	if msg := checkIdle(t.Context(), time.Millisecond)(); msg != (idleCheckMsg{}) {
		t.Errorf("in time, %v", msg)
	}
}
