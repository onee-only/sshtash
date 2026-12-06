// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package job is a view's work in the background, sshtash's screens' and a
// plugin tab's alike: numbered, so that the reply of work stopped, or begun
// again since, is told from the one asked for last and dropped; and
// cancelled, if it may be, as it is stopped.
package job

import (
	"context"
	"sync/atomic"
)

// next is the number the last job had: no two jobs, of any view, have one.
var next atomic.Uint64

// Job is work running, or none, the zero Job. A copy of a view has a copy
// of its job: stopping either cancels the work.
type Job struct {
	id   uint64
	stop context.CancelFunc
}

// Start is work under ctx, cancelled as it is stopped, and the context to
// do it in.
func Start(ctx context.Context) (Job, context.Context) {
	ctx, stop := context.WithCancel(ctx)
	return Job{
		id:   next.Add(1),
		stop: stop,
	}, ctx
}

// New is work that is not cancelled, only its reply dropped.
func New() Job { return Job{id: next.Add(1)} }

// ID is the number the job's reply carries, to be told by Is.
func (j Job) ID() uint64 { return j.id }

// Is reports whether a reply carrying id is the job's: a job's, and not
// one stopped or begun again since.
func (j Job) Is(id uint64) bool { return j.id != 0 && j.id == id }

// Running reports whether there is a job.
func (j Job) Running() bool { return j.id != 0 }

// Stop cancels the work, if it may be, and leaves no job.
func (j *Job) Stop() {
	if j.stop != nil {
		j.stop()
	}
	*j = Job{}
}
