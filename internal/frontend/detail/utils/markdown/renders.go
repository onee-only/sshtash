// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package markdown

import (
	"context"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/utils/slots"
)

// Key is what a rendering is of: ID (a revision, a file) at Width, for the
// background Dark is. The zero Key is nothing.
type Key struct {
	ID    string
	Width int
	Dark  bool
}

// Renders are a view's renderings, one at a time: a render started cannot
// be stopped, so the next waits for it, however often what the view wants
// changes meanwhile. The zero value is ready to use.
type Renders struct {
	// MaxBytes is the most Markdown each renders (see Render); 0 for any.
	MaxBytes int64
	// Slots, shared by a session's views, are what a render waits for
	// before it starts (see limits.Limits.Renders); nil for none.
	Slots *slots.Slots

	doing Key
	job   job.Job
}

// RenderedMsg is a rendering done: Out rendered for Key, or why not.
type RenderedMsg struct {
	job uint64
	Key Key
	Out string
	Err error
}

// Start renders raw for want, unless want is the zero Key or shown (what
// the view has), or another render is under way: nil then. A render that
// has not started by the time ctx, the view's, is done, never does.
func (r *Renders) Start(ctx context.Context, want, shown Key, raw string) tea.Cmd {
	if want == (Key{}) || want == shown || r.doing != (Key{}) {
		return nil
	}
	r.doing, r.job = want, job.New()
	id, maxBytes, s := r.job.ID(), r.MaxBytes, r.Slots
	return func() tea.Msg {
		release, err := s.Acquire(ctx)
		if err != nil {
			return RenderedMsg{
				job: id,
				Key: want,
				Err: err,
			}
		}
		defer release()
		out, err := Render(raw, want.Width, want.Dark, maxBytes)
		return RenderedMsg{
			job: id,
			Key: want,
			Out: out,
			Err: err,
		}
	}
}

// Done reports whether msg is the render under way, which is then done: a
// view's own reply, not another's.
func (r *Renders) Done(msg RenderedMsg) bool {
	if !r.job.Is(msg.job) {
		return false
	}
	r.doing = Key{}
	r.job.Stop()
	return true
}
