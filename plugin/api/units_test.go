// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package api

import (
	"errors"
	"strings"
	"testing"
	"time"
)

func TestDuration(t *testing.T) {
	for text, want := range map[string]time.Duration{
		"90s":   90 * time.Second,
		"1h30m": time.Hour + 30*time.Minute,
		"0s":    0,
	} {
		var d Duration
		if err := d.UnmarshalText([]byte(text)); err != nil {
			t.Errorf("%q: %v", text, err)
		} else if time.Duration(d) != want {
			t.Errorf("%q = %v, want %v", text, time.Duration(d), want)
		}
	}
	// Written as it is read back.
	b, err := Duration(time.Hour + 30*time.Minute).MarshalText()
	if err != nil || string(b) != "1h30m0s" {
		t.Errorf("MarshalText = %q, %v", b, err)
	}
	var got Duration
	if err := got.UnmarshalText(b); err != nil || time.Duration(got) != time.Hour+30*time.Minute {
		t.Errorf("round trip = %v, %v", time.Duration(got), err)
	}
	// Not a duration: the error names an example.
	var bad Duration
	if err := bad.UnmarshalText([]byte("lots")); err == nil || !strings.Contains(err.Error(), "30s") {
		t.Errorf("bad duration: %v", err)
	}
}

func TestSize(t *testing.T) {
	for text, want := range map[string]int64{
		"1048576": 1 << 20,
		"512KiB":  512 << 10,
		"2 GiB":   2 << 30,
		"10MB":    10e6,
		"3 B":     3,
		"0":       0,
	} {
		var s Size
		if err := s.UnmarshalText([]byte(text)); err != nil {
			t.Errorf("%q: %v", text, err)
		} else if int64(s) != want {
			t.Errorf("%q = %d, want %d", text, int64(s), want)
		}
	}
	// Written in bytes, read back the same.
	b, err := Size(512 << 10).MarshalText()
	if err != nil || string(b) != "524288" {
		t.Errorf("MarshalText = %q, %v", b, err)
	}
	var got Size
	if err := got.UnmarshalText(b); err != nil || int64(got) != 512<<10 {
		t.Errorf("round trip = %d, %v", int64(got), err)
	}
	// Not a size: negative, past the cap, or not a number.
	for _, text := range []string{"-1", "huge", "9999999999 GiB", "1.5MB", ""} {
		var bad Size
		if err := bad.UnmarshalText([]byte(text)); err == nil || !strings.Contains(err.Error(), "512KiB") {
			t.Errorf("%q: %v, want a size error", text, err)
		}
	}
}

func TestParseRemoteURL(t *testing.T) {
	e, err := ParseRemoteURL("https://github.com/me/x.git")
	if err != nil || e.Scheme != "https" || e.Host != "github.com" {
		t.Errorf("good URL: %+v, %v", e, err)
	}
	if _, err := ParseRemoteURL("https://me:token@github.com/x"); !errors.Is(err, ErrRemoteURL) {
		t.Errorf("credentials in a URL: %v, want ErrRemoteURL", err)
	}
}
