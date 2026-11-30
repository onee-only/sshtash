// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package license

import (
	"os/exec"
	"runtime/debug"
	"strings"
	"testing"
)

// TestNotices checks the notices are Go's, then those of the modules the
// build info lists alone, a replaced one's its replacement's, and one kept
// of none without any.
func TestNotices(t *testing.T) {
	info := &debug.BuildInfo{GoVersion: "go1.27.0", Deps: []*debug.Module{
		{Path: "example.com/a", Version: "v1.0.0"},
		{Path: "example.com/b", Version: "v2.0.0", Replace: &debug.Module{Path: "example.com/fork", Version: "v2.0.1"}},
		{Path: "example.com/c", Version: "v0.1.0", Replace: &debug.Module{Path: "../c"}},
		{Path: "example.com/none", Version: "v0.0.1"},
	}}
	texts := map[string]string{std: "go", "example.com/a": "a", "example.com/b": "b", "example.com/fork": "fork", "example.com/unused": "x"}
	want := []Notice{
		{Module: "Go", Version: "go1.27.0", Text: "go"},
		{Module: "example.com/a", Version: "v1.0.0", Text: "a"},
		{Module: "example.com/b", Version: "v2.0.0", Replaced: "example.com/fork v2.0.1", Text: "fork"},
		{Module: "example.com/c", Version: "v0.1.0", Replaced: "../c"},
		{Module: "example.com/none", Version: "v0.0.1"},
	}
	got := notices(info, texts)
	if len(got) != len(want) {
		t.Fatalf("%d notices, want %d: %+v", len(got), len(want), got)
	}
	for i := range want {
		if got[i] != want[i] {
			t.Errorf("notice %d = %+v, want %+v", i, got[i], want[i])
		}
	}
}

// TestVersion checks a tag is said as it is, a commit shortly, either
// marked if the tree had changes, and neither as (devel).
func TestVersion(t *testing.T) {
	vcs := func(rev, modified string) []debug.BuildSetting {
		return []debug.BuildSetting{{Key: "vcs.revision", Value: rev}, {Key: "vcs.modified", Value: modified}}
	}
	const rev = "02b44ecbec63e765fcc7f738feb134b98e18069a"
	for _, c := range []struct {
		main     string
		settings []debug.BuildSetting
		want     string
	}{
		{"v0.3.0", vcs(rev, "false"), "v0.3.0"},
		{"v0.3.0+dirty", vcs(rev, "true"), "v0.3.0 (modified)"},
		{"v0.0.0-20261129064014-02b44ecbec63", vcs(rev, "false"), "02b44ec"},
		{"v0.0.0-20261129064014-02b44ecbec63+dirty", vcs(rev, "true"), "02b44ec (modified)"},
		{"v0.3.1-0.20261129064014-02b44ecbec63", nil, "02b44ec"},
		{"v0.4.0-rc.1.0.20261129064014-02b44ecbec63", nil, "02b44ec"},
		{"v0.4.0-rc.1", nil, "v0.4.0-rc.1"},
		{"(devel)", vcs(rev, "true"), "02b44ec (modified)"},
		{"(devel)", nil, "(devel)"},
		{"", nil, "(devel)"},
	} {
		info := &debug.BuildInfo{Main: debug.Module{Version: c.main}, Settings: c.settings}
		if got := version(info); got != c.want {
			t.Errorf("%q %v: %q, want %q", c.main, c.settings, got, c.want)
		}
	}
}

// TestCredited checks every module sshtash and sshtash-mail may be built
// with, with every plugin and on the systems it is built for, has its
// notice kept, and the standard library has.
func TestCredited(t *testing.T) {
	if _, err := exec.LookPath("go"); err != nil {
		t.Skip("no go to list the modules with")
	}
	texts := credits()
	if strings.TrimSpace(texts[std]) == "" {
		t.Error("no notice of the standard library")
	}
	for _, goos := range []string{"linux", "darwin", "freebsd", "windows"} {
		cmd := exec.Command("go", "list", "-deps", "-tags", "plugin_all", "-f", "{{with .Module}}{{.Path}}{{end}}",
			"github.com/onee-only/sshtash/cmd/sshtash", "github.com/onee-only/sshtash/plugin/mail/cmd/sshtash-mail")
		cmd.Env = append(cmd.Environ(), "GOOS="+goos, "GOFLAGS=")
		out, err := cmd.Output()
		if err != nil {
			t.Fatalf("go list for %s: %v", goos, err)
		}
		for _, m := range strings.Fields(string(out)) {
			if m != "github.com/onee-only/sshtash" && strings.TrimSpace(texts[m]) == "" {
				t.Errorf("%s, built with on %s, has no notice: run make credits", m, goos)
			}
		}
	}
}
