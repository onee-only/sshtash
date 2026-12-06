// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/storage/metadata"
)

func TestRelTime(t *testing.T) {
	for d, want := range map[time.Duration]string{
		-time.Minute:               " 0s  ago", // a clock running behind
		0:                          " 0s  ago",
		59 * time.Second:           "59s  ago",
		45 * time.Minute:           "45m  ago",
		3 * time.Hour:              " 3h  ago",
		6 * 24 * time.Hour:         " 6d  ago",
		95 * 24 * time.Hour:        " 3mo ago",
		2 * 365 * 24 * time.Hour:   " 2y  ago",
		200 * 365 * 24 * time.Hour: "99y  ago",
	} {
		got := relTime(d)
		if got != want {
			t.Errorf("relTime(%v) = %q, want %q", d, got, want)
		}
		if len(got) != relTimeWidth {
			t.Errorf("relTime(%v) = %q is %d wide, want %d", d, got, len(got), relTimeWidth)
		}
	}
}

// TestUpdateTimesFromClock checks the list tells update times by the
// screen's clock, and leaves unknown ones out.
func TestUpdateTimesFromClock(t *testing.T) {
	now := time.Date(2026, 3, 14, 15, 0, 0, 0, time.UTC)
	repos := []metadata.Repo{
		{Name: "fresh", Created: now.AddDate(-1, 0, 0), LastUpdate: now.Add(-3 * time.Hour)},
		{Name: "stale", LastUpdate: now.AddDate(0, -4, 0)},
		{Name: "unknown"},
	}
	m := newModel(func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) { return repos, nil }, func() time.Time { return now })
	m = m.SetSize(100, 30)
	m, _ = m.Update(m.Init()())

	lines := strings.Split(ansi.Strip(m.View()), "\n")
	line := func(name string) string {
		for _, l := range lines {
			if strings.Contains(l, name) {
				return l
			}
		}
		t.Fatalf("%s not listed:\n%s", name, strings.Join(lines, "\n"))
		return ""
	}
	if l := line("fresh"); !strings.HasSuffix(strings.TrimRight(l, " │"), "upd:  3h  ago") || !strings.Contains(l, "(2025-03-14)") {
		t.Errorf("fresh = %q, want created 2025-03-14 and updated 3h ago", l)
	}
	if l := line("stale"); !strings.Contains(l, "upd:  4mo ago") {
		t.Errorf("stale = %q, want updated 4mo ago", l)
	}
	if l := line("unknown"); strings.Contains(l, "upd:") {
		t.Errorf("unknown = %q, want no update time", l)
	}
}

// TestMarksPrivate checks a private repository is marked so, next to its
// name, and a public one is not.
func TestMarksPrivate(t *testing.T) {
	created := time.Date(2026, 3, 14, 15, 0, 0, 0, time.UTC)
	repos := []metadata.Repo{
		{Name: "hidden", Private: true, Created: created},
		{Name: "secret", Private: true},
		{Name: "open", Created: created},
	}
	m := New(func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) { return repos, nil })
	m = m.SetSize(100, 30)
	m, _ = m.Update(m.Init()())
	v := ansi.Strip(m.View())
	for _, want := range []string{"hidden private (2026-03-14)", "secret private", "open (2026-03-14)"} {
		if !strings.Contains(v, want) {
			t.Errorf("%q not shown:\n%s", want, v)
		}
	}
	if strings.Count(v, "private") != 2 {
		t.Errorf("want two repositories marked private:\n%s", v)
	}
}
