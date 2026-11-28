// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package serve_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/cmd/sshtash/serve"
	"github.com/onee-only/sshtash/internal/config"
)

// configured is the configuration "serve args..." runs with.
func configured(t *testing.T, args ...string) (config.Config, error) {
	t.Helper()
	root := &cobra.Command{Use: "sshtash", SilenceUsage: true, SilenceErrors: true}
	conf.Register(root)
	cmd := serve.NewCmd()
	var got config.Config
	var gotErr error
	cmd.RunE = func(cmd *cobra.Command, _ []string) error {
		got, gotErr = serve.Configure(cmd)
		return nil
	}
	root.AddCommand(cmd)
	root.SetArgs(append([]string{"serve"}, args...))
	if err := root.Execute(); err != nil {
		t.Fatalf("Execute: %v", err)
	}
	return got, gotErr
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

// TestFlagsOverFile checks the flags given win over the file, and the file
// over the defaults, flag by flag: a flag left at its default does not undo
// the file.
func TestFlagsOverFile(t *testing.T) {
	t.Setenv(conf.Env, "")
	path := file(t, `
[server]
host = "0.0.0.0"
port = 2222
public_addr = "git.example.com:22"
[storage]
data = "/srv/sshtash"
`)
	c, err := configured(t, "--config", path, "--port", "3333", "--data", "here")
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.Host != "0.0.0.0" || c.Server.Port != 3333 || c.Server.PublicAddr != "git.example.com:22" || c.Storage.Data != "here" {
		t.Errorf("configured %+v", c)
	}
	if c.Server.HostKey != config.Default().Server.HostKey {
		t.Errorf("host key %q, want the default", c.Server.HostKey)
	}

	c, err = configured(t, "--host", "h", "--host-key", "k", "--public-addr", "p:1")
	if err != nil || c.Server.Host != "h" || c.Server.HostKey != "k" || c.Server.PublicAddr != "p:1" || c.Server.Port != 23234 {
		t.Errorf("without a file: %+v, %v", c, err)
	}
}

// TestConfigFromEnv checks SSHTASH_CONFIG names the file when --config does
// not, and that what the flags set is checked.
func TestConfigFromEnv(t *testing.T) {
	t.Setenv(conf.Env, file(t, "[server]\nport = 2222\n"))
	if c, err := configured(t); err != nil || c.Server.Port != 2222 {
		t.Errorf("from %s: %+v, %v", conf.Env, c, err)
	}
	if c, err := configured(t, "--config", file(t, "[server]\nport = 4444\n")); err != nil || c.Server.Port != 4444 {
		t.Errorf("--config over %s: %+v, %v", conf.Env, c, err)
	}
	if c, err := configured(t, "--config", ""); err != nil || c != config.Default() {
		t.Errorf("--config \"\": %+v, %v; want the defaults", c, err)
	}
	if _, err := configured(t, "--port", "0"); err == nil || !strings.Contains(err.Error(), "server.port") {
		t.Errorf("--port 0 err = %v", err)
	}
	t.Setenv(conf.Env, file(t, "[server]\nprot = 1\n"))
	if _, err := configured(t); err == nil {
		t.Error("a bad file named by the environment was taken")
	}
}
