// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package slots bounds how much of a kind of work the process does at once:
// each kind waits for a slot of its own, so one kind, however much of it
// there is, never holds up another.
package slots

import (
	"context"
	"sync"

	"github.com/onee-only/sshtash/internal/limits"
)

// The process's kinds of work, each with slots of its own, as many as
// limits.Get says as they are first waited for.
var (
	kinds            sync.Once
	work, pack, push *Slots
)

func made() {
	kinds.Do(func() {
		l := limits.Get()
		work, pack, push = New(l.Work, 1), New(l.Fetches, 1), New(l.Pushes, 0)
	})
}

// Work is the blames and diffs. go-git cannot stop either once it is
// computing, so a burst of them (many sessions, or one user flicking
// through files) would otherwise take every CPU.
func Work() *Slots { made(); return work }

// Pack is the fetches served, and what else is written to a client at its
// pace (a file as it is, raw). A fetch holds its slot for as long as the
// client takes to receive its pack, which must not hold back the blames
// and diffs the screens wait on.
func Pack() *Slots { made(); return pack }

// Push is the pushes received: so the admin's push does not wait for
// anonymous fetches, however many they are.
func Push() *Slots { made(); return push }

// Slots are n slots, and spare more kept for the admin: however many
// anonymous waits hold the others, a Reserved one is never held up
// behind them all.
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

// Cap is how many slots there are, those kept for the admin aside.
func (s *Slots) Cap() int { return cap(s.slots) }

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
