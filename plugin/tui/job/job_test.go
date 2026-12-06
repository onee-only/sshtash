// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package job

import (
	"context"
	"testing"
)

func TestJob(t *testing.T) {
	var zero Job
	if zero.Running() {
		t.Error("the zero job runs")
	}
	if zero.Is(0) || zero.Is(1) {
		t.Error("the zero job owns a reply")
	}

	ctx := context.Background()
	a, actx := Start(ctx)
	b := New()
	if a.ID() == b.ID() || a.ID() == 0 || b.ID() == 0 {
		t.Errorf("jobs share or lack a number: %d %d", a.ID(), b.ID())
	}
	if !a.Running() || !a.Is(a.ID()) || a.Is(b.ID()) || a.Is(0) {
		t.Error("a does not own its own reply alone")
	}
	if !b.Running() || !b.Is(b.ID()) {
		t.Error("b, made without a context, does not run")
	}

	a.Stop()
	if a.Running() || a.Is(a.ID()) {
		t.Error("a runs, stopped")
	}
	if actx.Err() == nil {
		t.Error("Start's context is not cancelled as the job stops")
	}
	b.Stop() // no context to cancel
	if b.Running() {
		t.Error("b runs, stopped")
	}
}
