// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/metadata"
)

// TestIdleTimeout checks a TUI session left without a key pressed is
// closed, saying why once the terminal is back; and that keys keep one
// open.
func TestIdleTimeout(t *testing.T) {
	const timeout = 300 * time.Millisecond
	f := serve(t, Options{Repos: metadata.NewService(catalog{}), IdleTimeout: timeout})

	sess, _, term := f.openTUI(t)
	term.waitFor(t, shows("TTY diagnostics"))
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
	f := serve(t, Options{Repos: metadata.NewService(catalog{}), IdleTimeout: time.Minute})
	sess, _, term := f.openTUI(t)
	term.waitFor(t, shows("TTY diagnostics"))
	term.press(t, "q")
	if err := waitEnd(t, sess); err != nil {
		t.Errorf("session ended with %v, want a clean exit", err)
	}
	<-term.done
	if strings.Contains(term.raw(), "sshtash: closed") {
		t.Errorf("a session quit was told it was idle")
	}
}

func TestShort(t *testing.T) {
	for d, want := range map[time.Duration]string{
		30 * time.Minute:        "30m",
		time.Hour:               "1h",
		90 * time.Minute:        "1h30m",
		10 * time.Second:        "10s",
		90 * time.Second:        "1m30s",
		300 * time.Millisecond:  "300ms",
		time.Hour + time.Second: "1h0m1s",
	} {
		if got := short(d); got != want {
			t.Errorf("short(%v) = %q, want %q", d, got, want)
		}
	}
}
