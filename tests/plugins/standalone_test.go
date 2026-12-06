// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugins_test

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/tests/utils/require"
)

// TestStandalone checks a plugin's programs of its own, under
// internal/plugin/<name>/cmd, are built apart from sshtash, as package
// plugin says: with nothing of its agent, nor of sshtash's but the
// daemon's side of utils/remote and units; and so with nothing of the
// screen or the repositories either.
func TestStandalone(t *testing.T) {
	require.Binaries(t, "go")
	entries, err := os.ReadDir(filepath.Join(root, "internal", "plugin"))
	if err != nil {
		t.Fatal(err)
	}
	for _, e := range entries {
		cmds := filepath.Join(root, "internal", "plugin", e.Name(), "cmd")
		if _, err := os.Stat(cmds); err != nil {
			continue
		}
		cmd := exec.Command("go", "list", "-deps", "-tags", "plugin_all", "./...")
		cmd.Dir = cmds
		cmd.Env = append(cmd.Environ(), "GOFLAGS=")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list %s: %v", cmds, err)
		}
		for _, err := range checkStandalone(e.Name(), strings.Fields(string(out))) {
			t.Error(err)
		}
	}
}

// TestCheckStandalone checks checkStandalone finds what is amiss.
func TestCheckStandalone(t *testing.T) {
	errs := checkStandalone("x", []string{
		"fmt",
		pluginPrefix + "x/internal/daemon",
		pluginPrefix + "x/cmd/x",
		pluginPrefix + "utils/remote",
		"github.com/onee-only/sshtash/internal/utils/units",
		pluginPrefix + "x/agent",
		pluginPrefix + "host",
		pluginPrefix + "y/internal/z",
		"github.com/onee-only/sshtash/internal/git",
		"charm.land/bubbletea/v2",
		"github.com/go-git/go-billy/v6",
	})
	if len(errs) != 6 {
		t.Errorf("errors %v, want 6", errs)
	}
}

// checkStandalone is what of deps, all a program of the plugin name is
// built with, it is not to be.
func checkStandalone(name string, deps []string) []error {
	const sshtash = "github.com/onee-only/sshtash/"
	ours := []string{
		pluginPrefix + "utils/remote",
		sshtash + "internal/utils/units",
	}
	screen := []string{
		"charm.land/bubbletea/",
		"github.com/go-git/",
	}
	var errs []error
	for _, pkg := range deps {
		own := strings.HasPrefix(pkg, pluginPrefix+name+"/") && !strings.HasPrefix(pkg, pluginPrefix+name+"/agent")
		allowed := own || slices.ContainsFunc(ours, func(p string) bool { return pkg == p || strings.HasPrefix(pkg, p+"/") })
		if strings.HasPrefix(pkg, sshtash) && !allowed ||
			slices.ContainsFunc(screen, func(p string) bool { return strings.HasPrefix(pkg, p) }) {
			errs = append(errs, fmt.Errorf("internal/plugin/%s/cmd is built with %s", name, pkg))
		}
	}
	return errs
}
