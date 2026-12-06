// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package markdown

import (
	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/plugin/tui/job"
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
// the view has), or another render is under way: nil then.
func (r *Renders) Start(want, shown Key, raw string) tea.Cmd {
	if want == (Key{}) || want == shown || r.doing != (Key{}) {
		return nil
	}
	r.doing, r.job = want, job.New()
	id := r.job.ID()
	return func() tea.Msg {
		out, err := Render(raw, want.Width, want.Dark)
		return RenderedMsg{job: id, Key: want, Out: out, Err: err}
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
