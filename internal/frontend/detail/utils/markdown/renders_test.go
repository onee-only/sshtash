// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package markdown

import (
	"context"
	"errors"
	"testing"

	"github.com/onee-only/sshtash/internal/utils/slots"
)

// TestRendersWait checks a render waits for a slot of its session's, and
// one whose view is gone before it gets one never starts.
func TestRendersWait(t *testing.T) {
	s := slots.New(1, 0)
	release, err := s.Acquire(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	want := Key{
		ID:    "readme",
		Width: 40,
	}

	r := Renders{Slots: s}
	gone, leave := context.WithCancel(t.Context())
	cmd := r.Start(gone, want, Key{}, "# hi")
	leave()
	if msg, ok := cmd().(RenderedMsg); !ok || !errors.Is(msg.Err, context.Canceled) || msg.Out != "" {
		t.Errorf("a render of a view gone: %+v", msg)
	}

	r = Renders{Slots: s}
	cmd = r.Start(t.Context(), want, Key{}, "# hi")
	done := make(chan RenderedMsg)
	go func() { done <- cmd().(RenderedMsg) }()
	release()
	if msg := <-done; msg.Err != nil || msg.Out == "" || !r.Done(msg) {
		t.Errorf("a render once a slot is free: %+v", msg)
	}
}
