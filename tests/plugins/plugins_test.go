// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugins_test

import (
	"bufio"
	"errors"
	"fmt"
	"go/parser"
	"go/token"
	"os"
	"path/filepath"
	"runtime/debug"
	"slices"
	"strconv"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/internal/plugin"
	// Every plugin, as cmd/sshtash/plugins.go imports them: one missing
	// here is not registered, which TestPluginsImported says.
	_ "github.com/onee-only/sshtash/internal/plugin/mail"
	_ "github.com/onee-only/sshtash/internal/plugin/mirror"
)

const pluginPrefix = "github.com/onee-only/sshtash/internal/plugin/"

// root is the repository's root.
var root = filepath.Join("..", "..")

// TestPluginsImported checks the plugins are wired as package plugin says:
// every internal/plugin/<name> with a register.go is imported in
// cmd/sshtash/plugins.go, its register.go is built with plugin_<name> or
// plugin_all alone, and the plugins registered are those the build's tags
// ask for, under their directories' names.
func TestPluginsImported(t *testing.T) {
	imported, err := importedPlugins(filepath.Join(root, "cmd", "sshtash", "plugins.go"))
	if err != nil {
		t.Fatal(err)
	}
	var registered []string
	for _, m := range plugin.Registered() {
		registered = append(registered, m.Name)
	}
	for _, err := range checkPlugins(filepath.Join(root, "internal", "plugin"), imported, registered, buildTags(t)) {
		t.Error(err)
	}
}

// TestCheckPlugins checks checkPlugins finds what is amiss.
func TestCheckPlugins(t *testing.T) {
	root := t.TempDir()
	write := func(rel, body string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o750); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	write("good/register.go", "// header\n\n//go:build plugin_good || plugin_all\n\npackage good\n")
	write("wrongtag/register.go", "//go:build plugin_other\n\npackage wrongtag\n")
	write("unimported/register.go", "//go:build plugin_unimported || plugin_all\n\npackage unimported\n")
	write("remote/remote.go", "package remote\n") // not a plugin

	errs := checkPlugins(root, []string{"good", "wrongtag", "gone"}, []string{"good", "stray"}, []string{"plugin_good"})
	var says []string
	for _, err := range errs {
		says = append(says, err.Error())
	}
	for _, want := range []string{
		"internal/plugin/wrongtag/register.go: built with",
		"internal/plugin/unimported is not imported",
		"plugins.go imports internal/plugin/gone",
		"stray is registered",
	} {
		if !slices.ContainsFunc(says, func(s string) bool { return strings.Contains(s, want) }) {
			t.Errorf("no error saying %q in %q", want, says)
		}
	}
	if len(errs) != 4 {
		t.Errorf("errors %q", says)
	}
	if errs := checkPlugins(root, []string{"good"}, nil, nil); slices.ContainsFunc(errs, func(e error) bool {
		return strings.Contains(e.Error(), "good") && strings.Contains(e.Error(), "not registered")
	}) {
		t.Error("good, not built in, was wanted registered")
	}
	if errs := checkPlugins(root, []string{"good"}, nil, []string{"plugin_all"}); !slices.ContainsFunc(errs, func(e error) bool { return strings.Contains(e.Error(), "good is not registered") }) {
		t.Errorf("good, built in by plugin_all and not registered, passed: %v", errs)
	}
}

// checkPlugins checks the plugins in root (the plugin directory) against
// imported, the plugin names plugins.go imports, registered, those
// registered, and tags, the build's.
func checkPlugins(root string, imported, registered, tags []string) []error {
	var errs []error
	entries, err := os.ReadDir(root)
	if err != nil {
		return []error{err}
	}
	var plugins []string
	for _, e := range entries {
		reg := filepath.Join(root, e.Name(), "register.go")
		if !e.IsDir() {
			continue
		}
		if _, err := os.Stat(reg); errors.Is(err, os.ErrNotExist) {
			continue // remote: not a plugin
		}
		name := e.Name()
		plugins = append(plugins, name)
		want := "//go:build plugin_" + name + " || plugin_all"
		if got, err := constraint(reg); err != nil {
			errs = append(errs, err)
		} else if got != want {
			errs = append(errs, fmt.Errorf("internal/plugin/%s/register.go: built with %q, want %q", name, got, want))
		}
		if !slices.Contains(imported, name) {
			errs = append(errs, fmt.Errorf("internal/plugin/%s is not imported in plugins.go", name))
		}
		built := slices.Contains(tags, "plugin_all") || slices.Contains(tags, "plugin_"+name)
		if built && !slices.Contains(registered, name) {
			errs = append(errs, fmt.Errorf("plugin %s is not registered, built with its tag: is its Manifest named otherwise?", name))
		}
	}
	for _, name := range imported {
		if !slices.Contains(plugins, name) {
			errs = append(errs, fmt.Errorf("plugins.go imports internal/plugin/%s, which has no register.go", name))
		}
	}
	for _, name := range registered {
		if !slices.Contains(plugins, name) {
			errs = append(errs, fmt.Errorf("plugin %s is registered, but there is no internal/plugin/%s with a register.go", name, name))
		}
	}
	return errs
}

// constraint is the //go:build line of the Go file at path.
func constraint(path string) (string, error) {
	f, err := os.Open(path)
	if err != nil {
		return "", err
	}
	defer func() { _ = f.Close() }()
	lines := bufio.NewScanner(f)
	for lines.Scan() {
		if l := lines.Text(); strings.HasPrefix(l, "//go:build ") {
			return l, nil
		}
	}
	return "", lines.Err()
}

// importedPlugins is the names of the plugins the Go file at path imports.
func importedPlugins(path string) ([]string, error) {
	f, err := parser.ParseFile(token.NewFileSet(), path, nil, parser.ImportsOnly)
	if err != nil {
		return nil, err
	}
	var names []string
	for _, imp := range f.Imports {
		p, err := strconv.Unquote(imp.Path.Value)
		if err != nil {
			return nil, err
		}
		if name, ok := strings.CutPrefix(p, pluginPrefix); ok && !strings.Contains(name, "/") {
			names = append(names, name)
		}
	}
	return names, nil
}

// buildTags is the tags the test was built with.
func buildTags(t *testing.T) []string {
	info, ok := debug.ReadBuildInfo()
	if !ok {
		t.Log("no build information: the plugins registered are not checked against the tags")
		return nil
	}
	for _, s := range info.Settings {
		if s.Key == "-tags" {
			return strings.Split(s.Value, ",")
		}
	}
	return nil
}
