// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package tasks

import "testing"

// done reports whether c is closed.
func done(c <-chan struct{}) bool {
	select {
	case <-c:
		return true
	default:
		return false
	}
}

// TestGroup checks a closed group starts nothing, and is done once what
// runs has ended, each once.
func TestGroup(t *testing.T) {
	var g Group
	end, ok := g.Start()
	if !ok || g.Running() != 1 {
		t.Fatalf("Start = %v, running %d", ok, g.Running())
	}
	c := g.Close()
	if done(c) {
		t.Error("done while a task runs")
	}
	if _, ok := g.Start(); ok {
		t.Error("a task started once closed")
	}
	end()
	end() // twice: counted out once
	if !done(c) || !done(g.Done()) || g.Running() != 0 {
		t.Errorf("not done once the task ended: running %d", g.Running())
	}
	if !done(g.Close()) {
		t.Error("closed again, not done")
	}
}

// TestGroupIdle checks a group closed with nothing running is done at
// once.
func TestGroupIdle(t *testing.T) {
	var g Group
	if done(g.Done()) {
		t.Error("done before it is closed")
	}
	if !done(g.Close()) {
		t.Error("closed idle, not done")
	}
}
