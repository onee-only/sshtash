// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin_test

import (
	"context"
	"slices"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
)

type nop struct{}

func (nop) Config() any { return nil }
func (nop) Start(context.Context, api.Host) (plugin.Hooks, error) {
	return plugin.Hooks{}, nil
}

func newNop() plugin.Plugin { return nop{} }

// panics is what f panics with, "" if it does not.
func panics(f func()) (said string) {
	defer func() {
		if v := recover(); v != nil {
			said, _ = v.(string)
		}
	}()
	f()
	return ""
}

// TestRegister checks plugins are listed by name, and what is refused:
// bad names, a name taken, no New, and registering once they are listed.
func TestRegister(t *testing.T) {
	plugin.Reset()
	defer plugin.Reset()
	for _, name := range []string{"zeta", "alpha", "mid-2"} {
		plugin.Register(plugin.Manifest{Name: name, New: newNop})
	}
	for _, c := range []struct {
		m    plugin.Manifest
		says string
	}{
		{plugin.Manifest{Name: "Upper", New: newNop}, "not a plugin name"},
		{plugin.Manifest{Name: "", New: newNop}, "not a plugin name"},
		{plugin.Manifest{Name: "a/b", New: newNop}, "not a plugin name"},
		{plugin.Manifest{Name: "9lives", New: newNop}, "not a plugin name"},
		{plugin.Manifest{Name: "nonew"}, "has no New"},
		{plugin.Manifest{Name: "alpha", New: newNop}, "registered twice"},
	} {
		if said := panics(func() { plugin.Register(c.m) }); !strings.Contains(said, c.says) {
			t.Errorf("Register(%q): panicked %q, want %q", c.m.Name, said, c.says)
		}
	}
	var names []string
	for _, m := range plugin.Registered() {
		names = append(names, m.Name)
	}
	if !slices.Equal(names, []string{"alpha", "mid-2", "zeta"}) {
		t.Errorf("Registered = %v", names)
	}
	if said := panics(func() { plugin.Register(plugin.Manifest{Name: "late", New: newNop}) }); !strings.Contains(said, "after the plugins were read") {
		t.Errorf("a late Register panicked %q", said)
	}
}
