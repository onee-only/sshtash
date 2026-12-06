// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package config_test

import (
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/utils/config"
	"github.com/onee-only/sshtash/internal/utils/units"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// write puts a configuration file holding body in a fresh directory, and
// returns its path.
func write(t *testing.T, body string) string {
	t.Helper()
	path := filepath.Join(t.TempDir(), "sshtash.toml")
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}

// TestLoad checks every key is read, and the host key and the data
// directory are taken as written, not from the file's directory.
func TestLoad(t *testing.T) {
	key := "ssh-ed25519 AAAAC3NzaC1lZDI1NTE5AAAAIOMqqnkVzrm0SdG6UOoqKLsabgH5C9okWi0dh2l9GKJl"
	path := write(t, `
source_url = "https://git.example.com/sshtash"

[server]
host = "0.0.0.0"
port = 2222
host_key = "keys/host"
public_addr = "git.example.com:22"
shutdown_timeout = "1m30s"
handshake_timeout = "5s"
max_connections = 10
max_connections_per_ip = 2
max_sessions_per_connection = 3
idle_timeout = "1h"
git_idle_timeout = "2m"

[storage]
data = "data"

[access]
admin_keys = ["`+key+` laptop"]
admin_addrs = ["127.0.0.1", "192.168.0.0/24"]

[limits]
work = 3
fetches = 5
pushes = 1
open_repositories = 8
file_size = "2MiB"
render_size = 1000
rename_limit = 50
`)
	c, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	want := config.Config{
		SourceURL: "https://git.example.com/sshtash",
		Server: config.Server{
			Host:                     "0.0.0.0",
			Port:                     2222,
			HostKey:                  "keys/host",
			PublicAddr:               "git.example.com:22",
			ShutdownTimeout:          units.Duration(90 * time.Second),
			HandshakeTimeout:         units.Duration(5 * time.Second),
			MaxConnections:           10,
			MaxConnectionsPerIP:      2,
			MaxSessionsPerConnection: 3,
			IdleTimeout:              units.Duration(time.Hour),
			GitIdleTimeout:           units.Duration(2 * time.Minute),
		},
		Storage: config.Storage{Data: "data"},
		Access: config.Access{
			AdminKeys:  []string{key + " laptop"},
			AdminAddrs: []string{"127.0.0.1", "192.168.0.0/24"},
		},
		Limits: config.Limits{
			Work: 3, Fetches: 5, Pushes: 1, OpenRepositories: 8,
			FileSize: 2 << 20, RenderSize: 1000, RenameLimit: 50,
		},
	}
	if !reflect.DeepEqual(c, want) {
		t.Errorf("Load =\n%+v\nwant\n%+v", c, want)
	}
	if got := c.Server.Addr(); got != "0.0.0.0:2222" {
		t.Errorf("Addr = %q", got)
	}
	if got := c.Server.CloneAddr(); got != "git.example.com:22" {
		t.Errorf("CloneAddr = %q, want public_addr", got)
	}
}

// TestLoadDefaults checks what a file leaves out, or sets empty, takes its
// default; and that absolute paths stay as written.
func TestLoadDefaults(t *testing.T) {
	for _, body := range []string{"", "[server]\n[storage]\n", "source_url = \"\"\n[server]\nhost = \"\"\nport = 0\n"} {
		c, err := config.Load(write(t, body))
		if err != nil {
			t.Fatalf("Load(%q): %v", body, err)
		}
		if !reflect.DeepEqual(c, config.Default()) {
			t.Errorf("Load(%q) = %+v, want the defaults %+v", body, c, config.Default())
		}
	}
	abs := filepath.Join(t.TempDir(), "elsewhere")
	c, err := config.Load(write(t, "[server]\nhost_key = \""+abs+"/key\"\n[storage]\ndata = \""+abs+"\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.HostKey != abs+"/key" || c.Storage.Data != abs {
		t.Errorf("absolute paths moved: %+v", c)
	}
	if got := config.Default().Server.CloneAddr(); got != "localhost:23234" {
		t.Errorf("CloneAddr without public_addr = %q, want where it listens", got)
	}
}

// TestLoadRefuses checks a file sshtash cannot run with is refused, saying
// what is wrong and where.
func TestLoadRefuses(t *testing.T) {
	for _, c := range []struct{ body, says string }{
		{"[server]\nprot = 22\n", "prot"},
		{"[sever]\nport = 22\n", "sever"},
		{"[server]\nport = \"22\"\n", "sshtash.toml: cannot decode config: 2:"},
		{"[server]\nport = 70000\n", "server.port 70000"},
		{"[server]\nport = -1\n", "server.port -1"},
		{"[server]\nshutdown_timeout = \"soon\"\n", "soon"},
		{"[server]\nshutdown_timeout = \"-1s\"\n", "shutdown_timeout"},
		{"[server]\nhandshake_timeout = \"-1s\"\n", "handshake_timeout"},
		{"[server]\nmax_connections = -1\n", "server.max_connections -1"},
		{"[server]\nmax_connections_per_ip = -1\n", "server.max_connections_per_ip -1"},
		{"[server]\nmax_sessions_per_connection = -1\n", "server.max_sessions_per_connection -1"},
		{"[server]\nidle_timeout = \"-1s\"\n", "server.idle_timeout"},
		{"[server]\ngit_idle_timeout = \"-1s\"\n", "server.git_idle_timeout"},
		{"[server]\npublic_addr = \"example.com\"\n", "public_addr"},
		{"[server]\npublic_addr = \":22\"\n", "public_addr"},
		{"[server]\npublic_addr = \"example.com:ssh\"\n", "public_addr"},
		{"[access]\nadmin_keys = [\"ssh-rsa nope\"]\n", "access.admin_keys[0]"},
		{"[access]\nadmin_addrs = [\"10.0.0.1\", \"example.com\"]\n", "access.admin_addrs[1]"},
		{"[access]\nadmin_addrs = \"10.0.0.1\"\n", "sshtash.toml: cannot decode config: 2:"},
		{"source_url = \"github.com/x\"\n", "source_url"},
		{"source_url = \"https://\"\n", "source_url"},
		{"[limits]\nwork = 0\n", "limits.work 0"},
		{"[limits]\nfetches = -1\n", "limits.fetches -1"},
		{"[limits]\npushes = 0\n", "limits.pushes 0"},
		{"[limits]\nopen_repositories = 0\n", "limits.open_repositories 0"},
		{"[limits]\nfile_size = 0\n", "limits.file_size 0"},
		{"[limits]\nrender_size = \"lots\"\n", "lots"},
		{"[limits]\nrename_limit = 0\n", "limits.rename_limit 0"},
		{"[limits]\nfiles = 1\n", "files"},
		{"not toml", "sshtash.toml: cannot decode config: 1:"},
	} {
		_, err := config.Load(write(t, c.body))
		if err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("Load(%q) err = %v, want one saying %q", c.body, err, c.says)
		}
	}
	if _, err := config.Load(filepath.Join(t.TempDir(), "missing.toml")); err == nil {
		t.Error("a missing file loaded")
	}
}

// TestParse checks a configuration is read from a reader as from a file,
// and its errors say where without a file.
func TestParse(t *testing.T) {
	c, err := config.Parse(strings.NewReader("[server]\nhost_key = \"keys/host\"\n[storage]\ndata = \"data\"\n"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Server.HostKey != "keys/host" || c.Storage.Data != "data" {
		t.Errorf("paths not as written: %+v", c)
	}
	if c, err := config.Parse(strings.NewReader("")); err != nil || !reflect.DeepEqual(c, config.Default()) {
		t.Errorf("empty = %+v, %v, want the defaults", c, err)
	}
	for _, refused := range []struct{ body, says string }{
		{"not toml", "config: cannot decode config: 1:"},
		{"[server]\nprot = 1\n", "config: unknown keys"},
		{"[limits]\nwork = 0\n", "limits.work 0"},
	} {
		if _, err := config.Parse(strings.NewReader(refused.body)); err == nil || !strings.HasPrefix(err.Error(), "config: ") || !strings.Contains(err.Error(), refused.says) {
			t.Errorf("Parse(%q) err = %v, want one saying %q", refused.body, err, refused.says)
		}
	}
}

// TestValidate checks what the flags may set over a file is checked too.
func TestValidate(t *testing.T) {
	if err := config.Default().Validate(); err != nil {
		t.Errorf("the defaults: %v", err)
	}
	c := config.Default()
	c.Server.ShutdownTimeout = 0
	if err := c.Validate(); err == nil {
		t.Error("no shutdown timeout validated")
	}
}

// TestLimitsZero checks a limit set to zero is no limit, while one left out
// is its default; and that the limit per address may not be over the one
// in all.
func TestLimitsZero(t *testing.T) {
	c, err := config.Load(write(t, "[server]\nmax_connections = 0\nmax_connections_per_ip = 0\nmax_sessions_per_connection = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if s := c.Server; s.MaxConnections != 0 || s.MaxConnectionsPerIP != 0 || s.MaxSessionsPerConnection != 0 {
		t.Errorf("set to 0: %+v", s)
	}
	c, err = config.Load(write(t, "[server]\nmax_connections = 0\n"))
	if err != nil {
		t.Fatal(err)
	}
	if d := config.Default().Server; c.Server.MaxConnectionsPerIP != d.MaxConnectionsPerIP || c.Server.MaxSessionsPerConnection != d.MaxSessionsPerConnection {
		t.Errorf("left out: %+v", c.Server)
	}
	if _, err := config.Load(write(t, "[server]\nmax_connections = 4\nmax_connections_per_ip = 5\n")); err == nil || !strings.Contains(err.Error(), "over server.max_connections") {
		t.Errorf("per address over all: %v", err)
	}
	if _, err := config.Load(write(t, "[server]\nmax_connections = 0\nmax_connections_per_ip = 5\n")); err != nil {
		t.Errorf("per address under no limit: %v", err)
	}
}

// TestHostKeyPath checks the host key is the one set, else in the data
// directory, else none: never a key where sshtash runs.
func TestHostKeyPath(t *testing.T) {
	c := config.Default()
	if got := c.HostKeyPath(); got != "" {
		t.Errorf("without data: %s", got)
	}
	c.Storage.Data = "/srv/sshtash"
	if got := c.HostKeyPath(); got != "/srv/sshtash/host_ed25519" {
		t.Errorf("with data: %s", got)
	}
	c.Server.HostKey = "/etc/key"
	if got := c.HostKeyPath(); got != "/etc/key" {
		t.Errorf("set: %s", got)
	}
}

// TestListensEverywhere checks which hosts are every address.
func TestListensEverywhere(t *testing.T) {
	for host, want := range map[string]bool{"0.0.0.0": true, "::": true, "": true, "localhost": false, "127.0.0.1": false, "git.example.com": false} {
		if got := (config.Server{Host: host}).ListensEverywhere(); got != want {
			t.Errorf("%q: %v, want %v", host, got, want)
		}
	}
}

// TestExample checks the example file in the repository loads, and says
// the defaults.
func TestExample(t *testing.T) {
	path := filepath.Join("..", "..", "..", "sshtash.example.toml")
	c, err := config.Load(path)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if want := config.Default(); !reflect.DeepEqual(c, want) {
		t.Errorf("the example says\n%+v\nwant the defaults\n%+v", c, want)
	}
}

// TestDev checks the development file loads, keeping the host key and the
// data under .temp, at the repository's root when run from there.
func TestDev(t *testing.T) {
	root := filepath.Join("..", "..", "..")
	c, err := config.Load(filepath.Join(root, "tests", "sshtash.dev.toml"))
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	// As written, for make, which runs at the repository's root.
	temp := ".temp"
	if want := filepath.Join(temp, ".ssh", "id_ed25519"); c.HostKeyPath() != want {
		t.Errorf("HostKeyPath = %s, want %s", c.HostKeyPath(), want)
	}
	if want := filepath.Join(temp, "data"); c.Storage.Data != want {
		t.Errorf("data = %s, want %s", c.Storage.Data, want)
	}
}

// TestPluginTables checks the plugins' tables are kept as read, for the
// plugins to decode, and that unknown keys elsewhere are still errors.
func TestPluginTables(t *testing.T) {
	c, err := config.Load(write(t, "[plugins.mirror]\nurl = \"x\"\n[plugins.ci]\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := map[string]any{"mirror": map[string]any{"url": "x"}, "ci": map[string]any{}}
	if !reflect.DeepEqual(c.Plugins, want) {
		t.Errorf("Plugins = %#v", c.Plugins)
	}
	if _, err := config.Load(write(t, "[plugin.mirror]\n")); err == nil {
		t.Error("[plugin.mirror], a misspelt table, loaded")
	}
}

// TestDefaultSizes checks the screens' tests are within the default
// limits.
func TestDefaultSizes(t *testing.T) {
	l := config.Default().Limits
	if l.FileSize != git_util.FileSize || l.RenderSize != git_util.RenderSize {
		t.Errorf("the default sizes are %d and %d, the tests' %d and %d", l.FileSize, l.RenderSize, git_util.FileSize, git_util.RenderSize)
	}
}
