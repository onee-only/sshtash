// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package drive

import (
	"fmt"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
)

// TestLive checks Live delivers each message as it comes, a command that
// waits holding back no other, and stops waiting for one not coming.
func TestLive(t *testing.T) {
	woken := make(chan struct{})
	l := Start(recorder{}, tea.Batch(
		func() tea.Msg { <-woken; return 2 },
		func() tea.Msg { return 1 },
	))
	if !l.Until(func(r recorder) bool { return len(r.got) == 1 }, 10*time.Second) {
		t.Fatalf("the reply waited for the waiting command: %v", l.Model().got)
	}
	if l.Until(func(r recorder) bool { return len(r.got) == 2 }, 20*time.Millisecond) {
		t.Fatalf("a waiting command replied: %v", l.Model().got)
	}
	close(woken)
	if !l.Until(func(r recorder) bool { return len(r.got) == 2 }, 10*time.Second) {
		t.Fatalf("not woken: %v", l.Model().got)
	}
	if got := fmt.Sprint(l.Model().got); got != "[1 2]" || !l.Saw(func(msg tea.Msg) bool { return msg == 2 }) {
		t.Errorf("delivered %s, want [1 2]", got)
	}
	l.Send(3)
	if got := fmt.Sprint(l.Model().got); got != "[1 2 3]" {
		t.Errorf("sent 3: %s", got)
	}
}
