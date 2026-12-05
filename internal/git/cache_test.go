// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"testing"
)

// TestReservedSlot checks that with every slot taken, a Reserved wait
// takes the one kept for the admin, and that no other wait ever does.
func TestReservedSlot(t *testing.T) {
	for name, slots := range map[string]chan struct{}{"work": workSlots, "pack": packSlots} {
		t.Run(name, func(t *testing.T) {
			var held []func()
			defer func() {
				for _, release := range held {
					release()
				}
			}()
			for range cap(slots) {
				release, err := acquire(t.Context(), slots)
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, release)
			}

			done, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := acquire(done, slots); err == nil {
				t.Fatal("a slot was taken past the limit")
			}
			// Blocks for good without a slot kept: the test times out.
			release, err := acquire(Reserved(t.Context()), slots)
			if err != nil {
				t.Fatal(err)
			}
			if _, err := acquire(done, slots); err == nil {
				t.Error("a wait not reserved took the admin's slot")
			}
			release()
		})
	}
}
