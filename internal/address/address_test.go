// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package address

import (
	"errors"
	"os/exec"
	"reflect"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/tests/utils/require"
)

func TestParse(t *testing.T) {
	cases := []struct {
		args []string
		want Target
	}{
		{[]string{"sshtash"}, Target{Repo: "sshtash"}},
		{[]string{"/sshtash.git"}, Target{Repo: "sshtash"}},
		{[]string{"sshtash@v1.2"}, Target{Repo: "sshtash", Rev: "v1.2"}},
		{[]string{"sshtash@user@feature"}, Target{Repo: "sshtash", Rev: "user@feature"}},
		{[]string{"sshtash@abc123", "--path=internal/git"}, Target{Repo: "sshtash", Rev: "abc123", Path: "internal/git"}},
		{[]string{"sshtash", "--path", "/a/../b/", "--raw"}, Target{Repo: "sshtash", Path: "b", Raw: true}},
		{[]string{"--raw", "sshtash", "--path=../../etc"}, Target{Repo: "sshtash", Path: "etc", Raw: true}},
		{[]string{"sshtash", "--path=/"}, Target{Repo: "sshtash"}},
		{[]string{"sshtash:3"}, Target{Repo: "sshtash", Item: api.Item{Num: 3}}},
		{[]string{"sshtash@main:12.patch", "--raw"}, Target{Repo: "sshtash", Rev: "main", Item: api.Item{Num: 12, Patch: true}, Raw: true}},
		{[]string{"--", "sshtash"}, Target{Repo: "sshtash"}},
	}
	for _, c := range cases {
		got, err := Parse(c.args)
		if err != nil || got != c.want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", c.args, got, err, c.want)
		}
	}
	bad := [][]string{
		nil, {"--raw"}, {"a", "b"}, {"-t", "a"}, {"--force", "a"}, {"a", "--path"},
		{"a", "--path=x", "--path=y"}, {"a@"}, {"@main"}, {"/"}, {"team/project"},
		{"a:"}, {"a:0"}, {"a:-1"}, {"a:+1"}, {"a:01"}, {"a:x"}, {"a:3.diff"}, {"a:3."}, {"a:3.patch.patch"},
		{"a:3", "--path=x"},
	}
	for _, args := range bad {
		if got, err := Parse(args); !errors.Is(err, ErrUsage) {
			t.Errorf("Parse(%q) = %+v, %v; want ErrUsage", args, got, err)
		}
	}
}

// TestArgsReadBack checks a Target's Args read back as it.
func TestArgsReadBack(t *testing.T) {
	for _, want := range []Target{
		{Repo: "a"},
		{Repo: "a", Rev: "0123abcd", Path: "dir/with space/f'q.go", Raw: true},
		{Repo: "a", Item: api.Item{Num: 3, Patch: true}},
	} {
		if got, err := Parse(want.Args()); err != nil || got != want {
			t.Errorf("Parse(%q) = %+v, %v; want %+v", want.Args(), got, err, want)
		}
	}
}

// TestCommand checks the command for a Target, run by a POSIX shell, gives
// ssh the words that, joined and split as the server does, read back as it.
func TestCommand(t *testing.T) {
	require.Binaries(t, "sh")
	sh, err := exec.LookPath("sh")
	if err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		host string
		t    Target
		want string // "" not to compare it
	}{
		{"forge.example:23234", Target{Repo: "sshtash", Rev: "abc", Path: "go.mod"}, "ssh -t -p 23234 forge.example sshtash@abc --path=go.mod"},
		{"forge.example:22", Target{Repo: "sshtash", Item: api.Item{Num: 3, Patch: true}, Raw: true}, "ssh forge.example sshtash:3.patch --raw"},
		{"[::1]:2222", Target{Repo: "a"}, "ssh -t -p 2222 ::1 a"},
		{"localhost:1", Target{Repo: "a", Path: "it's a $file; `x`"}, ""},
	}
	for _, c := range cases {
		cmd := c.t.Command(c.host)
		if c.want != "" && cmd != c.want {
			t.Errorf("Command = %s, want %s", cmd, c.want)
		}
		// What ssh sends, the shell's words after the flags and the host
		// joined by spaces, split again as a shell would, as the server
		// does.
		skip := `while [ "$1" = -t ] || [ "$1" = -p ]; do [ "$1" = -p ] && shift; shift; done; shift; eval "set -- $*"; printf '%s\000' "$@"`
		out, err := exec.Command(sh, "-c", "f() { "+skip+"; }; f "+strings.TrimPrefix(cmd, "ssh ")).Output()
		if err != nil {
			t.Fatalf("sh: %v", err)
		}
		args := strings.Split(strings.TrimSuffix(string(out), "\000"), "\000")
		if got, err := Parse(args); err != nil || !reflect.DeepEqual(got, c.t) {
			t.Errorf("%s: the server reads %+v, %v; want %+v", cmd, got, err, c.t)
		}
	}
}
