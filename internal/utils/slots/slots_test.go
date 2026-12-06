// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package slots

import (
	"context"
	"testing"
)

// TestReserved checks that with every slot taken, a Reserved wait takes
// the one kept for the admin, and that no other wait ever does; and that
// without one kept, a Reserved wait waits as any other.
func TestReserved(t *testing.T) {
	for name, s := range map[string]*Slots{"kept": New(3, 1), "none kept": New(2, 0)} {
		t.Run(name, func(t *testing.T) {
			var held []func()
			defer func() {
				for _, release := range held {
					release()
				}
			}()
			for range s.Cap() {
				release, err := s.Acquire(t.Context())
				if err != nil {
					t.Fatal(err)
				}
				held = append(held, release)
			}

			done, cancel := context.WithCancel(t.Context())
			cancel()
			if _, err := s.Acquire(done); err == nil {
				t.Fatal("a slot was taken past the limit")
			}
			if s.spare == nil {
				if _, err := s.Acquire(Reserved(done)); err == nil {
					t.Error("a Reserved wait took a slot none kept")
				}
				return
			}
			// Blocks for good without a slot kept: the test times out.
			release, err := s.Acquire(Reserved(t.Context()))
			if err != nil {
				t.Fatal(err)
			}
			if _, err := s.Acquire(done); err == nil {
				t.Error("a wait not reserved took the admin's slot")
			}
			release()
		})
	}
}

// TestNil checks the nil Slots never wait, but for a ctx done.
func TestNil(t *testing.T) {
	var s *Slots
	for range 3 {
		release, err := s.Acquire(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		defer release()
	}
	done, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err := s.Acquire(done); err == nil {
		t.Error("a wait on a done ctx took a slot")
	}
}
