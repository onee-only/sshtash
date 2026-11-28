// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package serve_test

import (
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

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
	if c, err := configured(t, "--config", ""); err != nil || !reflect.DeepEqual(c, config.Default()) {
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

// TestFileOnly checks what only the file sets reaches serve: the timeouts,
// the connection limits and who the admin is; and that an admin key that is
// not one is refused.
func TestFileOnly(t *testing.T) {
	t.Setenv(conf.Env, "")
	path := file(t, `
[server]
handshake_timeout = "3s"
idle_timeout = "5m"
git_idle_timeout = "7s"
max_connections = 7
max_connections_per_ip = 2
max_sessions_per_connection = 5
[access]
admin_addrs = ["10.0.0.0/8"]
`)
	c, err := configured(t, "--config", path, "--port", "3333")
	if err != nil {
		t.Fatal(err)
	}
	s := c.Server
	if s.HandshakeTimeout != config.Duration(3*time.Second) || s.IdleTimeout != config.Duration(5*time.Minute) ||
		s.GitIdleTimeout != config.Duration(7*time.Second) || s.MaxSessionsPerConnection != 5 ||
		s.MaxConnections != 7 || s.MaxConnectionsPerIP != 2 {
		t.Errorf("server: %+v", s)
	}
	policy, err := c.Access.Policy()
	if err != nil || !policy.AdminAddr(netip.MustParseAddr("10.1.2.3")) || policy.AdminAddr(netip.MustParseAddr("192.0.2.1")) {
		t.Errorf("access: %+v, %v", c.Access, err)
	}

	bad := file(t, "[access]\nadmin_keys = [\"ssh-ed25519 nope\"]\n")
	if _, err := configured(t, "--config", bad); err == nil || !strings.Contains(err.Error(), "access.admin_keys[0]") {
		t.Errorf("a bad admin key: %v", err)
	}
}

// TestHostKeyInData checks the host key is kept in the data directory the
// flags name, unless one is named.
func TestHostKeyInData(t *testing.T) {
	t.Setenv(conf.Env, "")
	c, err := configured(t, "--data", "/srv/data")
	if err != nil {
		t.Fatal(err)
	}
	if got := c.HostKeyPath(); got != "/srv/data/host_ed25519" {
		t.Errorf("HostKeyPath = %s", got)
	}
	if c, _ = configured(t, "--data", "/srv/data", "--host-key", "k"); c.HostKeyPath() != "k" {
		t.Errorf("named, HostKeyPath = %s", c.HostKeyPath())
	}
}
