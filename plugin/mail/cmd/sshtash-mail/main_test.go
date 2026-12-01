// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"
)

// TestNoScreen checks sshtash-mail is built with nothing of the screen,
// which it has none of: it imports plugin/api, not plugin or plugin/tui.
func TestNoScreen(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go to list the packages with")
	}
	cmd := exec.Command("go", "list", "-deps", "-tags", "plugin_all", ".")
	cmd.Env = append(cmd.Environ(), "GOFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	screen := []string{
		"charm.land/bubbletea/",
		"github.com/onee-only/sshtash/internal/frontend",
		"github.com/onee-only/sshtash/plugin/tui",
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == "github.com/onee-only/sshtash/plugin" ||
			slices.ContainsFunc(screen, func(p string) bool { return strings.HasPrefix(pkg, p) }) {
			t.Errorf("sshtash-mail is built with %s", pkg)
		}
	}
}
