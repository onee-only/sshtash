// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"strings"
	"sync/atomic"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
)

// idleModel ends a TUI program that goes timeout without a key pressed, the
// mouse used or text pasted: one left open and forgotten.
//
// It is measured in the program, not on the connection: a TUI being read
// sends nothing, which the connection would take for idle, and a client's
// keepalives would be taken for use.
type idleModel struct {
	tea.Model
	timeout time.Duration
	last    time.Time    // when the user last did something
	idled   *atomic.Bool // set when the program ends for being idle
}

// idleCheckMsg is when idleModel looks again at how long it has been idle.
type idleCheckMsg struct{}

// withIdleTimeout wraps m to end after timeout idle, setting idled when it
// does.
func withIdleTimeout(m tea.Model, timeout time.Duration, idled *atomic.Bool) idleModel {
	return idleModel{Model: m, timeout: timeout, last: time.Now(), idled: idled}
}

func (m idleModel) Init() tea.Cmd {
	return tea.Batch(m.Model.Init(), checkIdle(m.timeout))
}

func (m idleModel) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	switch msg.(type) {
	case idleCheckMsg:
		idle := time.Since(m.last)
		if idle >= m.timeout {
			m.idled.Store(true)
			return m, tea.Quit
		}
		return m, checkIdle(m.timeout - idle)
	case tea.KeyPressMsg, tea.MouseMsg, tea.PasteMsg:
		m.last = time.Now()
	}
	var cmd tea.Cmd
	m.Model, cmd = m.Model.Update(msg)
	return m, cmd
}

// checkIdle looks again in d.
func checkIdle(d time.Duration) tea.Cmd {
	return tea.Tick(d, func(time.Time) tea.Msg { return idleCheckMsg{} })
}

// short is d as time.Duration.String writes it, without its zero minutes
// and seconds: "30m" rather than "30m0s".
func short(d time.Duration) string {
	s := d.String()
	if strings.HasSuffix(s, "m0s") {
		s = strings.TrimSuffix(s, "0s")
	}
	if strings.HasSuffix(s, "h0m") {
		s = strings.TrimSuffix(s, "0m")
	}
	return s
}

// idledKey is the session's context key for the *atomic.Bool set when its
// TUI ended for being idle.
type idledKey struct{}

// idleNotice tells a client whose TUI ended for being idle why, once the
// terminal is back to what it was.
func idleNotice(timeout time.Duration) wish.Middleware {
	return func(next ssh.Handler) ssh.Handler {
		return func(sess ssh.Session) {
			next(sess)
			if idled, _ := sess.Context().Value(idledKey{}).(*atomic.Bool); idled != nil && idled.Load() {
				// The terminal is the client's again, without the TUI's
				// translation of newlines.
				wish.Print(sess, "sshtash: closed after "+short(timeout)+" without a key pressed\r\n")
			}
		}
	}
}
