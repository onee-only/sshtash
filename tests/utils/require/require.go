// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package require has a test skip when what it runs is not installed, or,
// where it must run (Env set), fail: so that it cannot pass by not
// running.
package require

import (
	"os"
	"os/exec"
	"strings"
	"testing"
)

// Env is the environment variable that has a binary missing fail the
// tests that run it, rather than skip them: set (to anything but "0")
// where they must run, as make test does.
const Env = "SSHTASH_REQUIRE_GIT"

// Required reports whether Env is set.
func Required() bool {
	v := os.Getenv(Env)
	return v != "" && v != "0"
}

// Binaries skips t if one of bins is not installed, or fails it if
// Required.
func Binaries(t testing.TB, bins ...string) {
	t.Helper()
	for _, bin := range bins {
		if _, err := exec.LookPath(bin); err != nil {
			if Required() {
				t.Fatalf("%s is not installed, and %s is set", bin, Env)
			}
			t.Skipf("%s is not installed (set %s=1 to fail instead)", bin, Env)
		}
	}
}

// GitEnv is the environment without what git takes from it of the
// repository and its configuration (GIT_DIR, GIT_WORK_TREE, GIT_CONFIG_*,
// …): a test running git under git, as a hook does, is not told of the
// repository it runs in.
func GitEnv() []string {
	var out []string
	for _, kv := range os.Environ() {
		if !strings.HasPrefix(kv, "GIT_") {
			out = append(out, kv)
		}
	}
	return out
}

// Must is v, to be taken by a test, failing it if err is not nil:
//
//	repo := require.Must(svc.Get(ctx, "proj"))(t)
func Must[T any](v T, err error) func(testing.TB) T {
	return func(t testing.TB) T {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
}
