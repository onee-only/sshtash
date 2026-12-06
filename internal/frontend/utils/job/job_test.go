// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package job

import (
	"context"
	"errors"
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
	if err := actx.Err(); err != nil {
		t.Errorf("Start's context is %v before the job stops", err)
	}

	id := a.ID()
	a.Stop()
	if a.Running() || a.Is(id) {
		t.Error("a runs, stopped")
	}
	if err := actx.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("Start's context is %v as the job stops, want cancelled", err)
	}
	id = b.ID()
	b.Stop() // no context to cancel
	if b.Running() || b.Is(id) {
		t.Error("b runs, stopped")
	}
}

// TestJobCopyStops checks stopping a copy of a job cancels the work of the
// job it was copied from.
func TestJobCopyStops(t *testing.T) {
	a, ctx := Start(context.Background())
	c := a
	c.Stop()
	if err := ctx.Err(); !errors.Is(err, context.Canceled) {
		t.Errorf("stopping a copy left the context %v", err)
	}
}
