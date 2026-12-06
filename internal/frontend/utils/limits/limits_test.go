// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package limits

import "testing"

// TestTooLarge checks how large is too large is said.
func TestTooLarge(t *testing.T) {
	if got := (Limits{FileSize: 10}).TooLarge("File"); got != "File is too large to display (over 10 bytes)." {
		t.Errorf("TooLarge = %q", got)
	}
	if got := (Limits{FileSize: 1 << 20}).TooLarge("README.md"); got != "README.md is too large to display (over 1 MiB)." {
		t.Errorf("TooLarge = %q", got)
	}
}
