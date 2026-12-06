// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package slots bounds how much of a kind of work is done at once: each
// kind waits for slots of its own, so one kind, however much of it there
// is, never holds up another.
package slots

import "context"

// Slots are n slots, and spare more kept for the admin: however many
// anonymous waits hold the others, a Reserved one is never held up
// behind them all. The nil Slots are as many as are waited for.
type Slots struct {
	slots chan struct{}
	spare chan struct{} // nil, never ready, for none
}

// New is n slots, and spare more kept for the admin.
func New(n, spare int) *Slots {
	s := &Slots{slots: make(chan struct{}, n)}
	if spare > 0 {
		s.spare = make(chan struct{}, spare)
	}
	return s
}

// Cap is how many slots there are, those kept for the admin aside: 0 for
// the nil Slots.
func (s *Slots) Cap() int {
	if s == nil {
		return 0
	}
	return cap(s.slots)
}

// ReservedKey is the context key under which true lets a wait for a slot
// take one kept for the admin too (see Reserved).
type ReservedKey struct{}

// Reserved is ctx, whose waits for a slot may take one kept for the admin
// too.
func Reserved(ctx context.Context) context.Context {
	return context.WithValue(ctx, ReservedKey{}, true)
}

// Acquire waits for one of the slots, or one kept for the admin if ctx is
// Reserved, giving up when ctx is done. The caller calls release when it
// is finished.
func (s *Slots) Acquire(ctx context.Context) (release func(), err error) {
	if s == nil {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		return func() {}, nil
	}
	var spare chan struct{} // nil, never ready, unless ctx is Reserved
	if reserved, _ := ctx.Value(ReservedKey{}).(bool); reserved {
		spare = s.spare
	}
	var got chan struct{}
	select {
	case s.slots <- struct{}{}:
		got = s.slots
	case spare <- struct{}{}:
		got = spare
	case <-ctx.Done():
		return nil, ctx.Err()
	}
	if err := ctx.Err(); err != nil {
		<-got
		return nil, err
	}
	return func() { <-got }, nil
}
