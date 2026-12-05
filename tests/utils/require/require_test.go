// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package require_test

import (
	"slices"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/tests/utils/require"
)

func TestRequired(t *testing.T) {
	for v, want := range map[string]bool{"": false, "0": false, "1": true, "yes": true} {
		t.Setenv(require.Env, v)
		if got := require.Required(); got != want {
			t.Errorf("%s=%q: %v, want %v", require.Env, v, got, want)
		}
	}
}

func TestGitEnv(t *testing.T) {
	t.Setenv("GIT_DIR", "/elsewhere/.git")
	t.Setenv("GIT_CONFIG_GLOBAL", "/elsewhere/config")
	t.Setenv("SSHTASH_TEST_KEPT", "1")
	env := require.GitEnv()
	if slices.ContainsFunc(env, func(kv string) bool { return strings.HasPrefix(kv, "GIT_") }) {
		t.Errorf("git's variables kept: %v", env)
	}
	if !slices.Contains(env, "SSHTASH_TEST_KEPT=1") {
		t.Error("another variable dropped")
	}
}
