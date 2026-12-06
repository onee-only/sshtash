// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server_test

import (
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/server"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// TestIdleTimeout checks a TUI session left without a key pressed is
// closed, saying why once the terminal is back; and that keys keep one
// open.
func TestIdleTimeout(t *testing.T) {
	const timeout = 300 * time.Millisecond
	f := serve(t, server.Options{Repos: metadata.NewService(catalog{}), IdleTimeout: timeout})

	sess, _, term := f.openTUI(t)
	term.waitFor(t, shows("Your TTY:"))
	// Keys that do nothing on the hello screen, for three timeouts.
	for range 9 {
		time.Sleep(timeout / 3)
		term.press(t, "x")
	}
	term.mu.Lock()
	ended := term.ended
	term.mu.Unlock()
	if ended {
		t.Fatal("a session in use was closed")
	}

	begun := time.Now()
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	if d := time.Since(begun); d < timeout/2 {
		t.Errorf("closed %v after the last key, want about %v", d, timeout)
	}
	<-term.done
	if term.vt.IsAltScreen() {
		t.Error("the terminal was left in the alternate screen")
	}
	if raw := term.raw(); !strings.Contains(raw, "sshtash: closed after 300ms without a key pressed\r\n") {
		t.Errorf("the client was not told why: %q", raw[max(0, len(raw)-200):])
	}
}

// TestIdleNoticeOnlyIfIdle checks a TUI session the user quits says
// nothing of being idle.
func TestIdleNoticeOnlyIfIdle(t *testing.T) {
	f := serve(t, server.Options{Repos: metadata.NewService(catalog{}), IdleTimeout: time.Minute})
	sess, _, term := f.openTUI(t)
	term.waitFor(t, shows("Your TTY:"))
	term.press(t, "q")
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	<-term.done
	if strings.Contains(term.raw(), "sshtash: closed") {
		t.Errorf("a session quit was told it was idle")
	}
}

// TestIdleNoticeOwnSession checks two TUIs on one connection are timed
// each on its own: the one left idle is closed and told so, the other,
// in use, is not.
func TestIdleNoticeOwnSession(t *testing.T) {
	const timeout = 400 * time.Millisecond
	f := serve(t, server.Options{Repos: metadata.NewService(catalog{}), IdleTimeout: timeout})
	client, err := f.dial()
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = client.Close() }()
	idle, idleTerm := openTUIOn(t, client)
	idleTerm.waitFor(t, shows("Your TTY:"))
	_, used := openTUIOn(t, client)
	used.waitFor(t, shows("Your TTY:"))

	done := make(chan error, 1)
	go func() { done <- idle.Wait() }() // not t's: no Fatal off its goroutine
	deadline := time.After(10 * time.Second)
	for {
		select {
		case <-deadline:
			t.Fatal("the idle session did not end")
		case err := <-done:
			if err != nil {
				t.Errorf("the idle session ended with %v, want a clean exit", err)
			}
			<-idleTerm.done
			if !strings.Contains(idleTerm.raw(), "sshtash: closed after 400ms") {
				t.Error("the idle session was not told why")
			}
			used.mu.Lock()
			ended := used.ended
			used.mu.Unlock()
			if ended {
				t.Error("the session in use was closed too")
			}
			return
		case <-time.After(timeout / 4):
			used.press(t, "x")
		}
	}
}
