// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package pane

import (
	"strings"
	"testing"

	"charm.land/bubbles/v2/viewport"
)

func TestScrollKey(t *testing.T) {
	vp := viewport.New(viewport.WithWidth(10), viewport.WithHeight(4))
	vp.SetHorizontalStep(HorizontalStep)
	vp.SetContentLines(strings.Split(strings.Repeat(strings.Repeat("x", 40)+"\n", 20), "\n"))
	for _, tc := range []struct {
		key  string
		y, x int
	}{
		{"j", 1, 0}, {"down", 2, 0}, {"k", 1, 0}, {"G", 17, 0}, {"g", 0, 0},
		{"pgdown", 4, 0}, {"pgup", 0, 0}, {"ctrl+d", 2, 0}, {"ctrl+u", 0, 0},
		{"l", 0, HorizontalStep}, {"right", 0, 2 * HorizontalStep}, {"h", 0, HorizontalStep}, {"left", 0, 0},
	} {
		if !ScrollKey(&vp, tc.key) {
			t.Fatalf("%s is not a scrolling key", tc.key)
		}
		if vp.YOffset() != tc.y || vp.XOffset() != tc.x {
			t.Errorf("after %s: at %d,%d, want %d,%d", tc.key, vp.YOffset(), vp.XOffset(), tc.y, tc.x)
		}
	}
	if ScrollKey(&vp, "n") {
		t.Error("n taken as a scrolling key")
	}
}

func TestSidePad(t *testing.T) {
	vp := viewport.New()
	if SidePad(&vp, false) != "" {
		t.Error("padded without a gutter")
	}
	vp.LeftGutterFunc = func(viewport.GutterContext) string { return "12 │ " }
	if got := SidePad(&vp, false); got != "     " {
		t.Errorf("SidePad = %q, want the gutter's width", got)
	}
	if SidePad(&vp, true) != "" {
		t.Error("padded wrapped lines")
	}
}
