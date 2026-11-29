// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mirror

import (
	"errors"
	"fmt"
	"os"
	"regexp"
	"slices"
	"strings"
	"time"

	"github.com/onee-only/sshtash/plugin"
)

// Config is [plugins.mirror].
type Config struct {
	// Interval is how often a pull mirror is fetched, and the longest a
	// failed sync waits to be tried again.
	Interval plugin.Duration `toml:"interval"`
	// Timeout is how long one sync may take.
	Timeout plugin.Duration `toml:"timeout"`
	// Workers is how many syncs run at once.
	Workers int `toml:"workers"`
	// MaxFetchSize is how much one fetch may read; 0 for no limit.
	MaxFetchSize plugin.Size `toml:"max_fetch_size"`
	// KnownHosts is the ssh hosts trusted; "" for known_hosts in the
	// plugin's directory.
	KnownHosts plugin.Path `toml:"known_hosts"`
	// CAFiles are PEM certificates trusted for https besides the system's.
	CAFiles []plugin.Path `toml:"ca_files"`
	// Credentials are what mirrors prove themselves with, by name.
	Credentials map[string]Credential `toml:"credentials"`
}

// Credential is a user and a password file, for https, or an ssh key,
// offered to its hosts alone.
type Credential struct {
	Hosts        []string    `toml:"hosts"`
	Username     string      `toml:"username"`
	PasswordFile plugin.Path `toml:"password_file"`
	// SSHKey is made if it is not there.
	SSHKey plugin.Path `toml:"ssh_key"`
}

// defaults is the configuration a table leaves as it is.
func defaults() Config {
	return Config{
		Interval:     plugin.Duration(time.Hour),
		Timeout:      plugin.Duration(10 * time.Minute),
		Workers:      2,
		MaxFetchSize: 2 << 30,
	}
}

// minInterval is how short Interval may be: a remote is not to be asked
// more often.
const minInterval = 5 * time.Minute

var credentialName = regexp.MustCompile(`^[a-z0-9][a-z0-9_-]*$`)

// Validate checks the configuration, as it is decoded.
func (c *Config) Validate() error {
	switch {
	case time.Duration(c.Interval) < minInterval:
		return fmt.Errorf("interval %v is under %v", time.Duration(c.Interval), minInterval)
	case c.Timeout <= 0:
		return fmt.Errorf("timeout %v is not positive", time.Duration(c.Timeout))
	case c.Workers < 1:
		return fmt.Errorf("workers %d is under 1", c.Workers)
	case c.MaxFetchSize < 0:
		return errors.New("max_fetch_size is negative")
	}
	for _, f := range c.CAFiles {
		if _, err := os.Stat(string(f)); err != nil {
			return fmt.Errorf("ca_files: %w", err)
		}
	}
	for name, cr := range c.Credentials {
		if err := cr.validate(name); err != nil {
			return fmt.Errorf("credentials.%s: %w", name, err)
		}
	}
	return nil
}

func (c Credential) validate(name string) error {
	switch {
	case !credentialName.MatchString(name):
		return errors.New("a name is lower-case letters, digits, dashes and underscores")
	case len(c.Hosts) == 0:
		return errors.New("hosts is empty: a credential is offered to its hosts alone")
	case (c.PasswordFile == "") == (c.SSHKey == ""):
		return errors.New("is either password_file, for https, or ssh_key")
	case c.SSHKey != "" && c.Username != "":
		return errors.New("username is for password_file: an ssh user is the URL's")
	case c.PasswordFile != "" && c.Username == "":
		return errors.New("password_file needs a username")
	}
	for _, h := range c.Hosts {
		if h == "" || strings.ContainsAny(h, "/:@ ") {
			return fmt.Errorf("hosts: %q is not a host name", h)
		}
	}
	if c.PasswordFile != "" {
		if err := private(string(c.PasswordFile)); err != nil {
			return fmt.Errorf("password_file: %w", err)
		}
	}
	return nil
}

// private checks path is a file, and warns of no one but its owner reading
// it by refusing it otherwise.
func private(path string) error {
	fi, err := os.Stat(path)
	if err != nil {
		return err
	}
	if fi.IsDir() {
		return fmt.Errorf("%s is a directory", path)
	}
	if fi.Mode().Perm()&0o077 != 0 {
		return fmt.Errorf("%s may be read by others than its owner (chmod 600 it)", path)
	}
	return nil
}

// names is the credentials' names, sorted.
func (c *Config) names() []string {
	out := make([]string, 0, len(c.Credentials))
	for name := range c.Credentials {
		out = append(out, name)
	}
	slices.Sort(out)
	return out
}

// offered is the credentials offered to host, sorted.
func (c *Config) offered(host string) []string {
	var out []string
	for _, name := range c.names() {
		if slices.Contains(c.Credentials[name].Hosts, host) {
			out = append(out, name)
		}
	}
	return out
}
