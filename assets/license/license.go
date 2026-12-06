// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package license is what sshtash is licensed under, which version of it
// this is, and the notices of what it is built with: those of every module
// its go.mod has are kept here (credits.json, CREDITS; see gen.go), and a
// binary shows those of the modules it was built with alone, as its build
// info lists them.
package license

import (
	_ "embed"
	"encoding/json"
	"regexp"
	"runtime/debug"
	"slices"
	"strings"
	"sync"
)

//go:generate go run gen.go

// Name is the license sshtash is under, as SPDX names it.
const Name = "AGPL-3.0-or-later"

// Source is where sshtash's source is, unless whoever runs it says it is
// elsewhere (they changed it).
const Source = "https://github.com/onee-only/sshtash"

//go:embed credits.json
var creditsJSON []byte

// std is the standard library's name in credits.json.
const std = "std"

// Notice is a module's license notice.
type Notice struct {
	Module, Version string
	// Replaced is what the module was replaced with, "path version", or
	// "" if it was not; the notice is then the replacement's.
	Replaced string
	// Text is the notice; "" if none is kept of the module.
	Text string
}

// Notices are those of what the running binary was built with: Go's first,
// then each module's, as its build info lists them. Nil if it has none.
func Notices() []Notice { return slices.Clone(built()) }

// built is Notices, found once: they do not change as the binary runs.
var built = sync.OnceValue(func() []Notice {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return nil
	}
	return notices(info, credits())
})

// credits is credits.json's notices, by module.
func credits() map[string]string {
	var cs []struct{ Module, Text string }
	if err := json.Unmarshal(creditsJSON, &cs); err != nil {
		panic("license: credits.json: " + err.Error()) // built in: a test reads it
	}
	out := make(map[string]string, len(cs))
	for _, c := range cs {
		out[c.Module] = c.Text
	}
	return out
}

func notices(info *debug.BuildInfo, texts map[string]string) []Notice {
	out := []Notice{{Module: "Go", Version: info.GoVersion, Text: texts[std]}}
	for _, d := range info.Deps {
		n := Notice{Module: d.Path, Version: d.Version, Text: texts[d.Path]}
		if r := d.Replace; r != nil {
			n.Replaced = strings.TrimSpace(r.Path + " " + r.Version)
			n.Text = texts[r.Path]
		}
		out = append(out, n)
	}
	return out
}

// Version is the running binary's: its tag ("v0.3.0"), else the commit it
// was built at ("02b44ec"), "(modified)" after either if the tree had
// changes; "(devel)" if neither is known.
func Version() string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		return devel
	}
	return version(info)
}

const devel = "(devel)"

// pseudo is a pseudo-version's commit, as Go stamps a build at a commit no
// tag names ("v0.0.0-20261129064014-02b44ecbec63").
var pseudo = regexp.MustCompile(`[-.](?:0\.)?\d{14}-([0-9a-f]{12})$`)

func version(info *debug.BuildInfo) string {
	settings := map[string]string{}
	for _, s := range info.Settings {
		settings[s.Key] = s.Value
	}
	v, dirty := strings.CutSuffix(info.Main.Version, "+dirty")
	dirty = dirty || settings["vcs.modified"] == "true"
	switch {
	case v == "" || v == devel:
		v = settings["vcs.revision"]
	case pseudo.MatchString(v):
		v = pseudo.FindStringSubmatch(v)[1]
	}
	if v == "" {
		return devel
	}
	if !strings.HasPrefix(v, "v") && len(v) > 7 {
		v = v[:7] // a commit
	}
	if dirty {
		v += " (modified)"
	}
	return v
}
