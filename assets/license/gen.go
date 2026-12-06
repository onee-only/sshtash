// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

//go:build ignore

// gen writes the dependencies' notices, as gocredits finds them in the
// module cache: credits.json, which sshtash builds in, and CREDITS, the
// same for people, both of every module sshtash's go.mod has; and
// internal/plugin/mail/CREDITS, of those sshtash-mail is built with alone. With
// -check, it writes nothing, and fails if any of them is not as it would
// write it.
//
// It runs in this directory (go generate), with the gocredits that
// $GOCREDITS names, or tools/gocredits.
package main

import (
	"bytes"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// root is the module's root, from this directory.
const root = "../.."

// std is the name gocredits gives the standard library, and the one
// credits.json does (see license.go).
const (
	gocreditsStd = "Go (the standard library)"
	std          = "std"
)

// daemon is sshtash-mail's main package, and daemonOSes the systems what
// it is built with is listed for: what it links differs by system.
var (
	daemon     = "./internal/plugin/mail/cmd/sshtash-mail"
	daemonOSes = []string{"linux", "darwin", "freebsd", "windows"}
)

// credit is a module's notice, as credits.json has it.
type credit struct {
	Module string `json:"module"`
	URL    string `json:"url"`
	Text   string `json:"text"`
}

func main() {
	check := flag.Bool("check", false, "fail if the files are not as they would be written, and write none")
	flag.Parse()
	if err := run(*check); err != nil {
		fmt.Fprintln(os.Stderr, "credits:", err)
		os.Exit(1)
	}
}

func run(check bool) error {
	credits, err := gocredits()
	if err != nil {
		return err
	}
	linked, err := daemonModules()
	if err != nil {
		return err
	}
	var mail []credit
	for _, c := range credits {
		if linked[c.Module] {
			mail = append(mail, c)
			delete(linked, c.Module)
		}
	}
	if len(linked) > 0 {
		return fmt.Errorf("sshtash-mail is built with modules gocredits found no notice of: %v", keys(linked))
	}

	js, err := json.MarshalIndent(credits, "", "\t")
	if err != nil {
		return err
	}
	files := []struct {
		path string
		data []byte
	}{
		{"credits.json", append(js, '\n')},
		{"CREDITS", text(credits)},
		{filepath.Join(root, "internal", "plugin", "mail", "CREDITS"), text(mail)},
	}
	var stale []string
	for _, f := range files {
		if check {
			if was, err := os.ReadFile(f.path); err != nil || !bytes.Equal(was, f.data) {
				stale = append(stale, filepath.Clean(f.path))
			}
			continue
		}
		if err := os.WriteFile(f.path, f.data, 0o644); err != nil {
			return err
		}
	}
	if len(stale) > 0 {
		return fmt.Errorf("not as the dependencies are, run make credits: %s", strings.Join(stale, ", "))
	}
	return nil
}

// gocredits is every module's notice, the standard library's first.
func gocredits() ([]credit, error) {
	bin := os.Getenv("GOCREDITS")
	if bin == "" {
		bin = filepath.Join(root, "tools", "gocredits")
	}
	out, err := output(exec.Command(bin, "-json", root))
	if err != nil {
		return nil, fmt.Errorf("gocredits (make tools installs it): %w", err)
	}
	var got struct {
		Licenses []struct{ Name, URL, Content string }
	}
	if err := json.Unmarshal(out, &got); err != nil {
		return nil, fmt.Errorf("gocredits: %w", err)
	}
	credits := make([]credit, 0, len(got.Licenses))
	for _, l := range got.Licenses {
		c := credit{Module: l.Name, URL: l.URL, Text: strings.TrimSpace(l.Content) + "\n"}
		if c.Module == gocreditsStd {
			c.Module = std
		}
		credits = append(credits, c)
	}
	if len(credits) == 0 || credits[0].Module != std {
		return nil, errors.New("gocredits listed no standard library first")
	}
	return credits, nil
}

// daemonModules is the modules sshtash-mail is built with, on any of
// daemonOSes, the standard library among them.
func daemonModules() (map[string]bool, error) {
	mods := map[string]bool{std: true}
	for _, goos := range daemonOSes {
		cmd := exec.Command("go", "list", "-deps", "-f", "{{with .Module}}{{.Path}}{{end}}", daemon)
		cmd.Dir = root
		cmd.Env = append(os.Environ(), "GOOS="+goos, "GOFLAGS=")
		out, err := output(cmd)
		if err != nil {
			return nil, fmt.Errorf("go list for %s: %w", goos, err)
		}
		for _, m := range strings.Fields(string(out)) {
			if m != "github.com/onee-only/sshtash" {
				mods[m] = true
			}
		}
	}
	return mods, nil
}

// text is credits for people, as gocredits writes them.
func text(credits []credit) []byte {
	var b bytes.Buffer
	for i, c := range credits {
		if i > 0 {
			b.WriteString("\n" + strings.Repeat("=", 64) + "\n\n")
		}
		name := c.Module
		if name == std {
			name = gocreditsStd
		}
		fmt.Fprintf(&b, "%s\n%s\n%s\n%s", name, c.URL, strings.Repeat("-", 64), c.Text)
	}
	return b.Bytes()
}

// output is cmd's output, or an error with what it said.
func output(cmd *exec.Cmd) ([]byte, error) {
	var stderr bytes.Buffer
	cmd.Stderr = &stderr
	out, err := cmd.Output()
	if err != nil {
		return nil, fmt.Errorf("%w: %s", err, strings.TrimSpace(stderr.String()))
	}
	return out, nil
}

func keys(m map[string]bool) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}
	return out
}
