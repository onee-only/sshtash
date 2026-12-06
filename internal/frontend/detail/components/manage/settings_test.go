// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package manage_test

import (
	"context"
	"errors"
	"strings"
	"sync"
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// stored is a setting's value, kept as a plugin would, refusing to save
// while refuse is set.
type stored struct {
	mu     sync.Mutex
	value  string
	sets   []string
	refuse error
	broken error // Get's
}

func (s *stored) setting(name string) ext.Setting {
	return ext.Setting{
		Name: name,
		Choices: []ext.Choice{
			{Value: "none", Name: "Closed", Note: "Takes nothing."},
			{Value: "issues", Name: "Issues only", Note: "Takes issues."},
			{Value: "all", Name: "Everything", Note: "Takes all."},
		},
		Get: func(context.Context) (string, error) {
			s.mu.Lock()
			defer s.mu.Unlock()
			return s.value, s.broken
		},
		Set: func(_ context.Context, v string) error {
			s.mu.Lock()
			defer s.mu.Unlock()
			s.sets = append(s.sets, v)
			if s.refuse != nil {
				return s.refuse
			}
			s.value = v
			return nil
		},
	}
}

// withSettings is the tab with settings, read.
func withSettings(t *testing.T, settings ...ext.Setting) host {
	h := newHost(t, &editor{})
	h.m = h.m.WithSettings(settings)
	if !strings.Contains(view(h), "Loading…") {
		t.Errorf("before they are read:\n%s", view(h))
	}
	return drive.Run(h, h.m.Init())
}

// TestSettings checks the plugins' settings are shown under their
// headings, between the repository and Delete, as they are read; that s
// switches between their choices, ←/→ and space, and ↑/↓ between them;
// that enter saves what was switched alone, and esc nothing.
func TestSettings(t *testing.T) {
	mail, other := &stored{value: "none"}, &stored{value: "all"}
	h := withSettings(t, mail.setting("Mail"), other.setting("Other"))
	v := view(h)
	if !strings.Contains(v, "Mail\n\nClosed\nTakes nothing.") || !strings.Contains(v, "Other\n\nEverything\nTakes all.") {
		t.Fatalf("the settings:\n%s", v)
	}
	if strings.Index(v, "Visibility") > strings.Index(v, "Mail") || strings.Index(v, "Other") > strings.Index(v, "Delete") {
		t.Errorf("not between the repository and Delete:\n%s", v)
	}
	if hints(h) != "e edit, s settings, D delete" {
		t.Errorf("hints %q", hints(h))
	}

	h = drive.Press(h, "s")
	if !h.m.Typing() || !strings.Contains(view(h), "‹ Closed ›") || hints(h) != "←/→ switch, ↑/↓ setting, enter save, esc cancel" {
		t.Fatalf("typing %v, hints %q:\n%s", h.m.Typing(), hints(h), view(h))
	}
	h = drive.Press(h, "right", "space", "left")
	if v := view(h); !strings.Contains(v, "‹ Issues only ›  (was Closed)") || !strings.Contains(v, "Takes issues.") {
		t.Errorf("switched:\n%s", v)
	}
	h = drive.Press(h, "esc")
	if h.m.Typing() || !strings.Contains(view(h), "Mail\n\nClosed") || len(mail.sets) != 0 {
		t.Errorf("esc: sets %v:\n%s", mail.sets, view(h))
	}

	h = drive.Press(h, "s", "right", "down", "left", "left", "up", "right")
	h = drive.Press(h, "enter")
	if h.m.Typing() || len(mail.sets) != 1 || mail.sets[0] != "all" || len(other.sets) != 1 || other.sets[0] != "none" {
		t.Errorf("enter: typing %v, sets %v %v:\n%s", h.m.Typing(), mail.sets, other.sets, view(h))
	}
	if v := view(h); !strings.Contains(v, "Mail\n\nEverything") || !strings.Contains(v, "Other\n\nClosed") {
		t.Errorf("after saving:\n%s", v)
	}
	// Nothing switched, nothing is saved.
	h = drive.Press(h, "s", "enter")
	if h.m.Typing() || len(mail.sets) != 1 {
		t.Errorf("enter with nothing switched: sets %v", mail.sets)
	}
}

// TestSettingRefused checks a setting not saved says why, and stays to be
// switched; one not read says why, and is not switched; and with none
// read, s does nothing.
func TestSettingRefused(t *testing.T) {
	ok, broken := &stored{value: "none", refuse: errors.New("the daemon is away")}, &stored{broken: errors.New("no answer")}
	h := withSettings(t, broken.setting("Broken"), ok.setting("Mail"))
	if v := view(h); !strings.Contains(v, "Broken\n\nCould not read it: No answer.") {
		t.Errorf("not read:\n%s", v)
	}
	h = drive.Press(h, "s", "down", "right", "enter")
	if !h.m.Typing() || len(ok.sets) != 1 || len(broken.sets) != 0 || !strings.Contains(view(h), "Not saved: The daemon is away.") {
		t.Errorf("refused: typing %v, sets %v %v:\n%s", h.m.Typing(), ok.sets, broken.sets, view(h))
	}
	ok.refuse = nil
	if h = drive.Press(h, "enter"); h.m.Typing() || strings.Contains(view(h), "Not saved") || !strings.Contains(view(h), "Mail\n\nIssues only") {
		t.Errorf("saved again: typing %v:\n%s", h.m.Typing(), view(h))
	}

	h = withSettings(t, broken.setting("Broken"))
	if h = drive.Press(h, "s"); h.m.Typing() || hints(h) != "e edit, D delete" {
		t.Errorf("s with nothing read: typing %v, hints %q", h.m.Typing(), hints(h))
	}
	bad := &stored{value: "some"}
	if v := view(withSettings(t, bad.setting("Bad"))); !strings.Contains(v, "It is some, which is not one of its choices.") {
		t.Errorf("read as no choice:\n%s", v)
	}
}

// TestScrolls checks a tab taller than it may be shows its top, scrolls,
// and shows what takes keys: the setting switched, the confirmation.
func TestScrolls(t *testing.T) {
	a, b := &stored{value: "none"}, &stored{value: "none"}
	h := withSettings(t, a.setting("First"), b.setting("Second"))
	h.m = h.m.SetSize(100, 10)
	if v := view(h); !strings.HasPrefix(v, "Repository") || len(strings.Split(v, "\n")) != 10 || !strings.Contains(hints(h), "↑/↓ scroll") {
		t.Fatalf("10 lines high, hints %q:\n%s", hints(h), v)
	}
	h = drive.Press(h, "down", "down")
	if v := view(h); strings.Contains(v, "Repository") || !strings.HasPrefix(v, "Name") {
		t.Errorf("down twice:\n%s", v)
	}
	h = drive.Press(h, "up", "up", "up")
	if !strings.HasPrefix(view(h), "Repository") {
		t.Errorf("up past the top:\n%s", view(h))
	}
	h = drive.Press(h, "s", "down")
	if v := view(h); !strings.Contains(v, "Second\n\n‹ Closed ›\nTakes nothing.") {
		t.Errorf("the second setting switched, not shown:\n%s", v)
	}
	h = drive.Press(h, "esc", "D")
	if v := view(h); !strings.Contains(v, "to delete it, for good:") {
		t.Errorf("the confirmation, not shown:\n%s", v)
	}
	h = drive.Press(h, "esc", "e")
	if v := view(h); !strings.HasPrefix(v, "Repository") {
		t.Errorf("the form, not shown from its top:\n%s", v)
	}
}
