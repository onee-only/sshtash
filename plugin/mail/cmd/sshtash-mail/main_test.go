// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

import (
	"os/exec"
	"slices"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/tests/utils/require"
)

// TestNoScreen checks sshtash-mail is built with nothing of the screen,
// which it has none of: it imports plugin/api, not plugin or plugin/tui;
// nor of the repositories, which plugin/api has only the types of.
func TestNoScreen(t *testing.T) {
	require.Binaries(t, "go")
	cmd := exec.Command("go", "list", "-deps", "-tags", "plugin_all", ".")
	cmd.Env = append(cmd.Environ(), "GOFLAGS=")
	out, err := cmd.Output()
	if err != nil {
		t.Fatalf("go list: %v", err)
	}
	screen := []string{
		"charm.land/bubbletea/",
		"github.com/go-git/",
		"github.com/onee-only/sshtash/internal/",
		"github.com/onee-only/sshtash/plugin/tui",
	}
	for _, pkg := range strings.Fields(string(out)) {
		if pkg == "github.com/onee-only/sshtash/plugin" ||
			slices.ContainsFunc(screen, func(p string) bool { return strings.HasPrefix(pkg, p) }) {
			t.Errorf("sshtash-mail is built with %s", pkg)
		}
	}
}
