// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package config reads sshtash's configuration from a TOML file:
//
//	source_url = "https://git.example.com/sshtash"
//
//	[server]
//	host = "0.0.0.0"
//	port = 23234
//	host_key = "keys/host_ed25519"
//	public_addr = "git.example.com:22"
//	shutdown_timeout = "30s"
//	handshake_timeout = "10s"
//	max_connections = 64
//	max_connections_per_ip = 16
//	idle_timeout = "30m"
//
//	[storage]
//	data = "/var/lib/sshtash"
//
//	[access]
//	admin_keys = ["ssh-ed25519 AAAA... laptop"]
//	admin_addrs = ["127.0.0.1", "192.168.0.0/24"]
//
//	[limits]
//	work = 4
//	fetches = 4
//	pushes = 2
//	open_repositories = 32
//	file_size = "1MiB"
//	render_size = "256KiB"
//	rename_limit = 1000
//
//	[plugins.mirror]
//	# the plugin's own keys
//
// Every key is optional: one left out, or set empty, takes its default
// (Default). A key the file has that sshtash does not know is an error, so a
// misspelt one is not silently ignored. Relative paths in the file are
// relative to the file's directory, not to wherever sshtash was started.
//
// The package knows nothing of flags: the commands read a Config, then set
// over it the flags given on the command line, and Validate the result.
package config

import (
	"bytes"
	"errors"
	"fmt"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"time"

	"github.com/pelletier/go-toml/v2"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/internal/access"
	"github.com/onee-only/sshtash/internal/limits"
	"github.com/onee-only/sshtash/plugin/api"
)

// DefaultSourceURL is where sshtash's source is: SourceURL's default.
const DefaultSourceURL = license.Source

// Config is the whole configuration.
type Config struct {
	// SourceURL is where the source of the sshtash running is, shown to
	// whoever uses it. Running a version of it changed, it is where the
	// changes are: the AGPL asks it of who serves it (its section 13).
	SourceURL string  `toml:"source_url"`
	Server    Server  `toml:"server"`
	Storage   Storage `toml:"storage"`
	Access    Access  `toml:"access"`
	Limits    Limits  `toml:"limits"`
	// Plugins is each plugin's table, [plugins.<name>], as read: a plugin
	// decodes its own (see internal/pluginhost), and is enabled by having
	// one.
	// Relative paths in them are relative to the file, as the others are:
	// the plugins' are resolved as they are decoded.
	Plugins map[string]any `toml:"plugins"`
}

// Server configures "sshtash serve".
type Server struct {
	// Host is the address to listen on.
	Host string `toml:"host"`
	// Port is the port to listen on.
	Port int `toml:"port"`
	// HostKey is the path of the server's private key, created there if
	// missing. Empty, it is host_ed25519 in the data directory (see
	// Config.HostKeyPath).
	HostKey string `toml:"host_key"`
	// PublicAddr is how clients reach the server, as host:port: the clone
	// addresses offered are built from it. Empty, it is Host and Port, which
	// is right only when clients reach the server where it listens.
	PublicAddr string `toml:"public_addr"`
	// ShutdownTimeout is how long sessions are given to end on shutdown,
	// before they are cut.
	ShutdownTimeout Duration `toml:"shutdown_timeout"`
	// HandshakeTimeout is how long a client is given to connect: to finish
	// the SSH handshake and authenticate. One that takes longer is cut, as
	// is a connection that goes this long without a session open.
	HandshakeTimeout Duration `toml:"handshake_timeout"`
	// MaxConnections is how many connections may be open at once, and
	// MaxConnectionsPerIP how many from one IP address. A connection over
	// either is closed at once. Zero is no limit; left out of a file, each
	// is its default.
	MaxConnections      int `toml:"max_connections"`
	MaxConnectionsPerIP int `toml:"max_connections_per_ip"`
	// MaxSessionsPerConnection is how many sessions (a TUI, a git command)
	// one connection may have open at once. One more is refused. Zero is no
	// limit, as for MaxConnections.
	MaxSessionsPerConnection int `toml:"max_sessions_per_connection"`
	// IdleTimeout ends a TUI session that goes this long without a key
	// pressed.
	IdleTimeout Duration `toml:"idle_timeout"`
	// GitIdleTimeout ends a git command (a clone, a fetch, a push) that
	// goes this long without data sent or received, its wait for a turn
	// included.
	GitIdleTimeout Duration `toml:"git_idle_timeout"`
}

// Storage configures where repositories are kept, for "sshtash serve" and
// "sshtash local".
type Storage struct {
	// Data is the directory the catalog (sshtash.db) and the repositories
	// (repos/) are kept in, created if missing. It is needed: set here or
	// by --data.
	Data string `toml:"data"`
}

// Access is who the admin is, for "sshtash serve" (see internal/access):
// whoever authenticates with one of AdminKeys, or connects from one of
// AdminAddrs. Everyone else may only read public repositories. With neither
// set, nobody is the admin.
type Access struct {
	// AdminKeys are the admin's public keys, each a line of an
	// authorized_keys file.
	AdminKeys []string `toml:"admin_keys"`
	// AdminAddrs are the addresses the admin connects from, each an IP
	// address or a CIDR prefix.
	AdminAddrs []string `toml:"admin_addrs"`
}

// Limits is how much of its work sshtash does at once, and how large what
// it reads to show may be (see internal/limits). Each is at least 1.
type Limits struct {
	// Work is how many blames and diffs are computed at once; half the
	// CPUs by default.
	Work int `toml:"work"`
	// Fetches is how many fetches are served, and files written raw, at
	// once; half the CPUs by default.
	Fetches int `toml:"fetches"`
	// Pushes is how many pushes are received at once.
	Pushes int `toml:"pushes"`
	// OpenRepositories is how many repositories are kept open, each with
	// what was read of it cached.
	OpenRepositories int `toml:"open_repositories"`
	// FileSize is how large a file is read to be shown or diffed, or a
	// README to be rendered.
	FileSize api.Size `toml:"file_size"`
	// RenderSize is how large Markdown is rendered, or text highlighted.
	RenderSize api.Size `toml:"render_size"`
	// RenameLimit is how many files a diff may add and delete for renames
	// among them to be found by their content.
	RenameLimit int `toml:"rename_limit"`
}

// Limits is l, as internal/limits has them.
func (l Limits) Limits() limits.Limits {
	return limits.Limits{
		Work: l.Work, Fetches: l.Fetches, Pushes: l.Pushes, OpenRepositories: l.OpenRepositories,
		FileSize: int64(l.FileSize), RenderSize: int64(l.RenderSize), RenameLimit: l.RenameLimit,
	}
}

// Policy is the access policy a reads.
func (a Access) Policy() (*access.Policy, error) {
	p, err := access.New(a.AdminKeys, a.AdminAddrs)
	if err != nil {
		return nil, fmt.Errorf("config: access.%w", err)
	}
	return p, nil
}

// Duration is a time.Duration written as time.ParseDuration reads it:
// "30s", "1m30s".
type Duration time.Duration

// UnmarshalText reads a Duration.
func (d *Duration) UnmarshalText(text []byte) error {
	v, err := time.ParseDuration(string(text))
	if err != nil {
		return err
	}
	*d = Duration(v)
	return nil
}

// Default is the configuration with nothing set.
func Default() Config {
	l := limits.Default()
	return Config{
		SourceURL: DefaultSourceURL,
		Server: Server{
			Host:                     "localhost",
			Port:                     23234,
			ShutdownTimeout:          Duration(30 * time.Second),
			HandshakeTimeout:         Duration(10 * time.Second),
			MaxConnections:           64,
			MaxConnectionsPerIP:      16,
			MaxSessionsPerConnection: 4,
			IdleTimeout:              Duration(30 * time.Minute),
			GitIdleTimeout:           Duration(time.Minute),
		},
		Limits: Limits{
			Work: l.Work, Fetches: l.Fetches, Pushes: l.Pushes, OpenRepositories: l.OpenRepositories,
			FileSize: api.Size(l.FileSize), RenderSize: api.Size(l.RenderSize), RenameLimit: l.RenameLimit,
		},
	}
}

// Load reads the configuration file at path over Default, and validates it.
// A file that is missing, is not TOML, has keys sshtash does not know or
// values of the wrong kind is an error saying where.
func Load(path string) (Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return Config{}, fmt.Errorf("config: %w", err)
	}
	// Over the defaults: what the file leaves out keeps its default, and
	// what it sets to zero, a limit, is zero.
	c := Default()
	dec := toml.NewDecoder(bytes.NewReader(raw)).DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		return Config{}, decodeError(path, err)
	}

	// The file's paths are relative to it. (No default is a path.)
	dir := filepath.Dir(path)
	c.Server.HostKey = under(dir, c.Server.HostKey)
	c.Storage.Data = under(dir, c.Storage.Data)
	c = c.withDefaults()

	if err := c.Validate(); err != nil {
		return Config{}, fmt.Errorf("%s: %w", path, err)
	}
	return c, nil
}

// decodeError is err, from decoding the file at path, said with where in
// the file it is.
func decodeError(path string, err error) error {
	var strict *toml.StrictMissingError
	if errors.As(err, &strict) {
		return fmt.Errorf("config: %s: unknown keys:\n%s", path, strict.String())
	}
	var de *toml.DecodeError
	if errors.As(err, &de) {
		row, col := de.Position()
		return fmt.Errorf("config: %s:%d:%d: %s\n%s", path, row, col, de.Error(), de.String())
	}
	return fmt.Errorf("config: %s: %w", path, err)
}

// under is p relative to dir, if it is relative and set.
func under(dir, p string) string {
	if p == "" || filepath.IsAbs(p) {
		return p
	}
	return filepath.Join(dir, p)
}

// withDefaults is c with what is left unset taken from Default.
func (c Config) withDefaults() Config {
	d := Default()
	if c.SourceURL == "" {
		c.SourceURL = d.SourceURL
	}
	if c.Server.Host == "" {
		c.Server.Host = d.Server.Host
	}
	if c.Server.Port == 0 {
		c.Server.Port = d.Server.Port
	}
	if c.Server.ShutdownTimeout == 0 {
		c.Server.ShutdownTimeout = d.Server.ShutdownTimeout
	}
	if c.Server.HandshakeTimeout == 0 {
		c.Server.HandshakeTimeout = d.Server.HandshakeTimeout
	}
	if c.Server.IdleTimeout == 0 {
		c.Server.IdleTimeout = d.Server.IdleTimeout
	}
	if c.Server.GitIdleTimeout == 0 {
		c.Server.GitIdleTimeout = d.Server.GitIdleTimeout
	}
	return c
}

// Validate reports whether c can be run with.
func (c Config) Validate() error {
	s := c.Server
	switch {
	case s.Port < 1 || s.Port > 65535:
		return fmt.Errorf("config: server.port %d is not a port (1–65535)", s.Port)
	case s.ShutdownTimeout <= 0:
		return fmt.Errorf("config: server.shutdown_timeout %v is not positive", time.Duration(s.ShutdownTimeout))
	case s.HandshakeTimeout <= 0:
		return fmt.Errorf("config: server.handshake_timeout %v is not positive", time.Duration(s.HandshakeTimeout))
	case s.MaxConnections < 0:
		return fmt.Errorf("config: server.max_connections %d is negative", s.MaxConnections)
	case s.MaxConnectionsPerIP < 0:
		return fmt.Errorf("config: server.max_connections_per_ip %d is negative", s.MaxConnectionsPerIP)
	case s.MaxConnections > 0 && s.MaxConnectionsPerIP > s.MaxConnections:
		return fmt.Errorf("config: server.max_connections_per_ip %d is over server.max_connections %d",
			s.MaxConnectionsPerIP, s.MaxConnections)
	case s.MaxSessionsPerConnection < 0:
		return fmt.Errorf("config: server.max_sessions_per_connection %d is negative", s.MaxSessionsPerConnection)
	case s.IdleTimeout <= 0:
		return fmt.Errorf("config: server.idle_timeout %v is not positive", time.Duration(s.IdleTimeout))
	case s.GitIdleTimeout <= 0:
		return fmt.Errorf("config: server.git_idle_timeout %v is not positive", time.Duration(s.GitIdleTimeout))
	}
	for name, n := range map[string]int64{
		"work": int64(c.Limits.Work), "fetches": int64(c.Limits.Fetches), "pushes": int64(c.Limits.Pushes),
		"open_repositories": int64(c.Limits.OpenRepositories), "file_size": int64(c.Limits.FileSize),
		"render_size": int64(c.Limits.RenderSize), "rename_limit": int64(c.Limits.RenameLimit),
	} {
		if n < 1 {
			return fmt.Errorf("config: limits.%s %d is under 1", name, n)
		}
	}
	if u, err := url.Parse(c.SourceURL); err != nil || u.Scheme == "" || u.Host == "" {
		return fmt.Errorf("config: source_url %q is not a URL", c.SourceURL)
	}
	if _, err := c.Access.Policy(); err != nil {
		return err
	}
	if s.PublicAddr != "" {
		host, port, err := net.SplitHostPort(s.PublicAddr)
		if err != nil {
			return fmt.Errorf("config: server.public_addr %q is not host:port: %w", s.PublicAddr, err)
		}
		if n, err := strconv.Atoi(port); host == "" || err != nil || n < 1 || n > 65535 {
			return fmt.Errorf("config: server.public_addr %q is not host:port", s.PublicAddr)
		}
	}
	return nil
}

// HostKeyPath is the server's private key: Server.HostKey, or else
// host_ed25519 in the data directory. With neither it is "": nothing where
// sshtash runs is taken for the key.
func (c Config) HostKeyPath() string {
	switch {
	case c.Server.HostKey != "":
		return c.Server.HostKey
	case c.Storage.Data != "":
		return filepath.Join(c.Storage.Data, "host_ed25519")
	}
	return ""
}

// ListensEverywhere reports whether the server listens on every address
// ("0.0.0.0", "::", ""), where clients cannot be sent: the clone addresses
// need PublicAddr then.
func (s Server) ListensEverywhere() bool {
	ip, err := netip.ParseAddr(s.Host)
	return s.Host == "" || (err == nil && ip.IsUnspecified())
}

// Addr is the address the server listens on, as host:port.
func (s Server) Addr() string {
	return net.JoinHostPort(s.Host, strconv.Itoa(s.Port))
}

// CloneAddr is how clients reach the server, as host:port: PublicAddr, or
// else Addr.
func (s Server) CloneAddr() string {
	if s.PublicAddr != "" {
		return s.PublicAddr
	}
	return s.Addr()
}
