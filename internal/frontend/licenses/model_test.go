// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package licenses

import (
	"fmt"
	"strings"
	"testing"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

func plain(m Model) string { return ansi.Strip(m.View()) }

// some is Go's notice and n modules', m01 replaced and m02 without a
// notice.
func some(n int) []license.Notice {
	out := []license.Notice{{Module: "Go", Version: "go1.27.0", Text: "Copyright The Go Authors.\n"}}
	for i := range n {
		nt := license.Notice{Module: fmt.Sprintf("example.com/m%02d", i), Version: "v1.0.0", Text: fmt.Sprintf("notice %02d\n", i)}
		switch i {
		case 1:
			nt.Replaced = "example.com/fork v1.0.1"
		case 2:
			nt.Text = ""
		}
		out = append(out, nt)
	}
	return out
}

// TestList checks each module is listed with its version, a replaced one
// saying with what and one without a notice saying so, the screen as high
// as it is given.
func TestList(t *testing.T) {
	m := New(some(3), 100, 20)
	v := plain(m)
	for _, want := range []string{
		"Licenses",
		"> Go",
		"go1.27.0",
		"example.com/m01  v1.0.0 → replaced by example.com/fork v1.0.1",
		"example.com/m02  v1.0.0 · no notice",
	} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q:\n%s", want, v)
		}
	}
	if n := len(strings.Split(m.View(), "\n")); n != 20 {
		t.Errorf("%d lines, want 20", n)
	}
}

// TestFollows checks the list scrolls to keep the cursor shown, and keys
// past either end stay at it.
func TestFollows(t *testing.T) {
	m := New(some(40), 100, 15)
	m = drive.Press(m, "up")
	if m.cursor != 0 {
		t.Errorf("up at the top: cursor %d", m.cursor)
	}
	m = drive.Press(m, "G")
	if m.cursor != 40 || !strings.Contains(plain(m), "> example.com/m39") {
		t.Errorf("G: cursor %d:\n%s", m.cursor, plain(m))
	}
	m = drive.Press(m, "down", "g")
	if m.cursor != 0 || !strings.Contains(plain(m), "> Go") {
		t.Errorf("g: cursor %d:\n%s", m.cursor, plain(m))
	}
	m = drive.Press(m, "pgdown")
	if !strings.Contains(plain(m), "> example.com/m") || strings.Contains(plain(m), "go1.27.0") {
		t.Errorf("pgdown:\n%s", plain(m))
	}
}

// TestNotice checks enter shows the module's notice, wrapped to the width
// and scrolled; a replaced one says so, one without a notice says there is
// none; and esc or q go back to the list, where the cursor was, while
// leaving the list is the caller's.
func TestNotice(t *testing.T) {
	notices := some(3) // m02 last
	notices[0].Text = strings.Repeat("word ", 40) + "\n" + strings.Repeat("line\n", 30)
	m := New(notices, 40, 12)
	m = drive.Press(m, "enter")
	v := plain(m)
	if !strings.Contains(v, "Go go1.27.0") || !strings.Contains(v, "word word") {
		t.Fatalf("Go's notice:\n%s", v)
	}
	for _, l := range strings.Split(v, "\n") {
		if ansi.StringWidth(l) > 40 {
			t.Errorf("a line wider than 40: %q", l)
		}
	}
	m = drive.Press(m, "G")
	if !strings.HasSuffix(strings.TrimSpace(strings.Split(plain(m), "\n")[8]), "line") || m.scroll == 0 {
		t.Errorf("G did not scroll to the end:\n%s", plain(m))
	}
	for _, key := range []string{"esc", "q"} {
		m = drive.Press(New(notices, 40, 12), "down", "down", "enter")
		if !strings.Contains(plain(m), "Replaced by example.com/fork v1.0.1") {
			t.Errorf("the replaced notice:\n%s", plain(m))
		}
		m = drive.Press(m, key)
		if m.open || m.cursor != 2 {
			t.Errorf("%s on a notice: open %v, cursor %d", key, m.open, m.cursor)
		}
		if _, cmd := m.Update(drive.Key(key)); cmd == nil || cmd() != (BackMsg{}) {
			t.Errorf("%s on the list did not leave", key)
		}
	}
	m = drive.Press(New(notices, 60, 12), "G", "enter")
	if !strings.Contains(plain(m), "No notice is kept of example.com/m02") {
		t.Errorf("a module without a notice:\n%s", plain(m))
	}
}
