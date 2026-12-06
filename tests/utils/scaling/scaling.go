// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package scaling checks work grows with its input no faster than it
// should: not by how long it takes, which depends on the machine and what
// else it runs (the race detector, other tests), but by how much longer
// it takes on an input some times as large.
package scaling

import (
	"testing"
	"time"
)

// factor is how many times larger the larger input is.
const factor = 8

// tries is how many times each is run: the fastest is taken, the others
// having waited on what else ran.
const tries = 3

// Linear checks run(n) takes no more than about factor times as long at
// factor*n as at n: linear work takes factor times as long, quadratic
// factor², and Linear fails at half that, allowing for the larger input's
// caches and allocation.
func Linear(t testing.TB, n int, run func(n int)) {
	t.Helper()
	small, large := fastest(n, run), fastest(factor*n, run)
	if large > small*factor*factor/2 {
		t.Errorf("%d times the input took %v, against %v: %.0f times as long", factor, large, small, float64(large)/float64(small))
	}
}

func fastest(n int, run func(n int)) time.Duration {
	best := time.Duration(1<<63 - 1)
	for range tries {
		start := time.Now()
		run(n)
		best = min(best, time.Since(start))
	}
	return max(best, time.Microsecond)
}
