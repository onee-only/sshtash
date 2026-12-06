// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package scaling

import (
	"testing"
	"time"
)

// recorder is a test that records whether it failed.
type recorder struct {
	testing.TB
	failed bool
}

func (r *recorder) Helper()               {}
func (r *recorder) Errorf(string, ...any) { r.failed = true }

// TestLinear checks linear work passes and quadratic fails.
func TestLinear(t *testing.T) {
	unit := 20 * time.Microsecond
	for name, c := range map[string]struct {
		work func(n int) time.Duration
		fail bool
	}{
		"linear":    {func(n int) time.Duration { return time.Duration(n) * unit }, false},
		"constant":  {func(int) time.Duration { return 10 * unit }, false},
		"quadratic": {func(n int) time.Duration { return time.Duration(n*n) * unit }, true},
	} {
		r := &recorder{TB: t}
		Linear(r, 10, func(n int) { time.Sleep(c.work(n)) })
		if r.failed != c.fail {
			t.Errorf("%s: failed %v, want %v", name, r.failed, c.fail)
		}
	}
}
