// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package widget_test

import (
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
)

func TestAgo(t *testing.T) {
	now := time.Date(2026, 11, 30, 12, 0, 0, 0, time.UTC)
	for d, want := range map[time.Duration]string{
		10 * time.Second:    "just now",
		5 * time.Minute:     "5m ago",
		47 * time.Hour:      "47h ago",
		4 * 24 * time.Hour:  "4d ago",
		90 * 24 * time.Hour: "2026-09-01",
	} {
		if got := widget.Ago(now, now.Add(-d)); got != want {
			t.Errorf("%v: %q, want %q", d, got, want)
		}
	}
	if got := widget.Ago(now, time.Time{}); got != "—" {
		t.Errorf("no time: %q", got)
	}
	if got := widget.FirstLine("one\ntwo"); got != "one" {
		t.Errorf("FirstLine %q", got)
	}
}

// TestOneLine checks pasted text is put on one line: breaks at its end
// dropped, those within it spaces.
func TestOneLine(t *testing.T) {
	for in, want := range map[string]string{
		"name":           "name",
		"name\n":         "name",
		"a\r\nb\nc\rd\n": "a b c d",
	} {
		if got := widget.OneLine(in); got != want {
			t.Errorf("OneLine(%q) = %q, want %q", in, got, want)
		}
	}
}
