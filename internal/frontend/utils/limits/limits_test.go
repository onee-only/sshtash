// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package limits

import "testing"

// TestTooLarge checks how large is too large is said.
func TestTooLarge(t *testing.T) {
	if got := (Limits{FileSize: 10}).TooLarge(); got != "over 10 bytes" {
		t.Errorf("TooLarge = %q", got)
	}
	if got := (Limits{FileSize: 1 << 20}).TooLarge(); got != "over 1 MiB" {
		t.Errorf("TooLarge = %q", got)
	}
}
