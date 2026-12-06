// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package load_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/utils/config"
)

// loaded is what "sshtash sub args..." loads, sub having a flag of each
// kind bound to the configuration, and --data; and the loader.
func loaded(t *testing.T, args ...string) (config.Config, *load.Loader, error) {
	t.Helper()
	root := &cobra.Command{
		Use:           "sshtash",
		SilenceUsage:  true,
		SilenceErrors: true,
	}
	load.Register(root)
	var (
		got    config.Config
		l      *load.Loader
		gotErr error
	)
	sub := &cobra.Command{
		Use: "sub",
		RunE: func(cmd *cobra.Command, _ []string) error {
			l = load.New(cmd, nil)
			got, gotErr = l.Config()
			return nil
		},
	}
	load.String(sub, "host", "", func(c *config.Config) *string { return &c.Server.Host })
	load.Int(sub, "port", "", func(c *config.Config) *int { return &c.Server.Port })
	load.Data(sub)
	root.AddCommand(sub)
	root.SetArgs(append([]string{"sub"}, args...))
	if err := root.Execute(); err != nil {
		return config.Config{}, nil, err
	}
	return got, l, gotErr
}

// file writes a configuration file and returns its path.
func file(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sshtash.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestFlagsOverFile checks a flag given wins over the file, and the file
// over the defaults, flag by flag: one not given does not undo the file,
// though its default is the default's.
func TestFlagsOverFile(t *testing.T) {
	t.Setenv(load.Env, "")
	path := file(t, "[server]\nhost = \"0.0.0.0\"\nport = 2222\n[storage]\ndata = \"/srv\"\n")

	c, l, err := loaded(t, "--config", path)
	if err != nil || c.Server.Host != "0.0.0.0" || c.Server.Port != 2222 || c.Storage.Data != "/srv" {
		t.Errorf("the file alone: %+v, %v", c, err)
	}
	if l.Path() != path {
		t.Errorf("Path %q, want the file", l.Path())
	}
	c, _, err = loaded(t, "--config", path, "--port", "3333", "--data", "here")
	if err != nil || c.Server.Host != "0.0.0.0" || c.Server.Port != 3333 || c.Storage.Data != "here" {
		t.Errorf("flags over the file: %+v, %v", c, err)
	}
	c, l, err = loaded(t, "--host", "h")
	if err != nil || c.Server.Host != "h" || c.Server.Port != config.Default().Server.Port {
		t.Errorf("a flag over the defaults: %+v, %v", c, err)
	}
	if l.Path() != "" {
		t.Errorf("no file, Path %q", l.Path())
	}
	if c, _, err := loaded(t); err != nil || !reflect.DeepEqual(c, config.Default()) {
		t.Errorf("nothing given: %+v, %v; want the defaults", c, err)
	}
}

// TestFlagDefaults checks the flags say the defaults they stand for.
func TestFlagDefaults(t *testing.T) {
	cmd := &cobra.Command{Use: "sub"}
	load.String(cmd, "host", "", func(c *config.Config) *string { return &c.Server.Host })
	load.Int(cmd, "port", "", func(c *config.Config) *int { return &c.Server.Port })
	d := config.Default()
	if f := cmd.Flags().Lookup("host"); f.DefValue != d.Server.Host || f.Value.Type() != "string" {
		t.Errorf("--host: default %q, type %s", f.DefValue, f.Value.Type())
	}
	if f := cmd.Flags().Lookup("port"); f.DefValue != "23234" || f.Value.Type() != "int" {
		t.Errorf("--port: default %q, type %s", f.DefValue, f.Value.Type())
	}
}

// TestRefused checks what the flags set is validated, a flag that does not
// parse is refused, and so is a bad file.
func TestRefused(t *testing.T) {
	t.Setenv(load.Env, "")
	if _, _, err := loaded(t, "--port", "0"); err == nil || !strings.Contains(err.Error(), "server.port") {
		t.Errorf("--port 0: %v", err)
	}
	if _, _, err := loaded(t, "--port", "many"); err == nil {
		t.Error("--port many was taken")
	}
	if _, _, err := loaded(t, "--config", file(t, "[server]\nprot = 1\n")); err == nil {
		t.Error("a bad file was taken")
	}
	if _, _, err := loaded(t, "--config", filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("a missing file was taken")
	}
}

// TestEnv checks SSHTASH_CONFIG names the file when --config does not.
func TestEnv(t *testing.T) {
	t.Setenv(load.Env, file(t, "[server]\nport = 2222\n"))
	if c, _, err := loaded(t); err != nil || c.Server.Port != 2222 {
		t.Errorf("from %s: %+v, %v", load.Env, c, err)
	}
	if c, _, err := loaded(t, "--config", file(t, "[server]\nport = 4444\n")); err != nil || c.Server.Port != 4444 {
		t.Errorf("--config over %s: %+v, %v", load.Env, c, err)
	}
	if c, _, err := loaded(t, "--config", ""); err != nil || !reflect.DeepEqual(c, config.Default()) {
		t.Errorf("--config \"\": %+v, %v; want the defaults", c, err)
	}
}
