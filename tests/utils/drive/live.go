// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package drive

import (
	"time"

	tea "charm.land/bubbletea/v2"
)

// Live drives a model as a Bubble Tea program would, for a model whose
// commands do not all return: one that waits for a change, say, as a
// plugin's tab does. Its commands run in goroutines of their own, as with
// Run, but nothing waits for them to return; their messages are delivered
// as they come, in the order they come, as the test asks for them with
// Until.
type Live[M Model[M]] struct {
	m    M
	out  *stream
	next int       // the index in out of the next message to deliver
	seen []tea.Msg // the messages delivered, in order
}

// Start starts driving m, running cmd.
func Start[M Model[M]](m M, cmd tea.Cmd) *Live[M] {
	l := &Live[M]{m: m, out: newStream()}
	l.run(cmd)
	return l
}

func (l *Live[M]) run(cmd tea.Cmd) {
	if cmd != nil {
		go exec(cmd, l.out, false)
	}
}

// Model is the model as it stands.
func (l *Live[M]) Model() M { return l.m }

// Send delivers msg to the model now, running what it starts.
func (l *Live[M]) Send(msg tea.Msg) {
	m, cmd := l.m.Update(msg)
	l.m = m
	l.run(cmd)
}

// Press sends key presses, as Press does.
func (l *Live[M]) Press(keys ...string) {
	for _, k := range keys {
		l.Send(Key(k))
	}
}

// Until delivers the messages the model's commands yield, as they come,
// until ok says the model is as the test waits for it to be; false if it is
// not within d. ok is asked before each message, and after the last.
func (l *Live[M]) Until(ok func(M) bool, d time.Duration) bool {
	stop := time.NewTimer(d)
	defer stop.Stop()
	for !ok(l.m) {
		msg, got := l.out.at(l.next, stop.C)
		if !got {
			return false
		}
		l.next++
		if p, isPanic := msg.(panicked); isPanic {
			panic(p.v)
		}
		l.seen = append(l.seen, msg)
		l.Send(msg)
	}
	return true
}

// Saw reports whether a message the model's commands yielded, and Until
// delivered, is one match says it waits for.
func (l *Live[M]) Saw(match func(tea.Msg) bool) bool {
	for _, msg := range l.seen {
		if match(msg) {
			return true
		}
	}
	return false
}
