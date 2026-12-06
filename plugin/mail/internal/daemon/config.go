// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"errors"
	"fmt"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	"github.com/pelletier/go-toml/v2"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// loopback reports whether host is a loopback address, or localhost.
func loopback(host string) bool {
	if strings.EqualFold(host, "localhost") {
		return true
	}
	ip, err := netip.ParseAddr(host)
	return err == nil && ip.IsLoopback()
}

// Config is sshtash-mail's configuration file.
type Config struct {
	// Socket is where sshtash asks the daemon: "unix:///path", as the
	// plugin's endpoint says, or "http://host:port" on a loopback address
	// alone: whoever reaches it may do all the admin does, and is not
	// asked who they are.
	Socket string `toml:"socket"`
	// Data is where the mail is kept: every message, as it came.
	Data pluginapi.Path `toml:"data"`
	// Domain is the domain repositories are mailed at: <repo>@<domain>.
	Domain string `toml:"domain"`
	// Admins are the admin's addresses: a message from one, verified, is
	// the admin's.
	Admins []string `toml:"admins"`
	// MaxSize is how large a message may be.
	MaxSize pluginapi.Size `toml:"max_size"`

	SMTP   SMTP     `toml:"smtp"`
	Send   *Send    `toml:"send"`
	Notify []Notify `toml:"notify"`
	Limits Limits   `toml:"limits"`
}

// Limits is how much the daemon takes, and does at once. Each is at
// least 1.
type Limits struct {
	// ThreadMessages is the most messages a thread takes: past it, a
	// message is refused, to be sent to another. Each message more costs
	// the whole thread written again.
	ThreadMessages int `toml:"thread_messages"`
	// Patches is the most patches a series may have: a message of one
	// said to have more is filed as a comment, not as a patch with as
	// many places kept for the others.
	Patches int `toml:"patches"`
	// Recipients is how many of the daemon's addresses one message may
	// be to.
	Recipients int `toml:"recipients"`
	// Reading is how many messages are read and taken at once, each up to
	// MaxSize in memory: one more waits its turn, as long as its client
	// may be waited on.
	Reading int `toml:"reading"`
	// OutboxWorkers is how many mails and hooks are sent at once: a
	// smarthost or a hook slow to answer holds up only those for it.
	OutboxWorkers int `toml:"outbox_workers"`
	// Bounces is how many bounces in a row stop an address being mailed.
	Bounces int `toml:"bounces"`
}

// SMTP is how mail comes in.
type SMTP struct {
	// Listen is the address SMTP is taken at, ":25" most often: mail
	// straight from the senders, checked with SPF and DKIM.
	Listen string `toml:"listen"`
	// LMTP is the address LMTP is taken at, from a mail server that took
	// the mail (and is trusted to have): checked with DKIM alone. A
	// "unix:///path" is a socket.
	LMTP string `toml:"lmtp"`
	// TLSCert and TLSKey, PEM files, offer STARTTLS over SMTP.
	TLSCert pluginapi.Path `toml:"tls_cert"`
	TLSKey  pluginapi.Path `toml:"tls_key"`
	// MaxConnections is how many connections one address may have at once
	// (one IPv6 /64, which one host may have all of), and MaxTotal how
	// many all of them may.
	MaxConnections int `toml:"max_connections"`
	MaxTotal       int `toml:"max_total_connections"`
	// Timeout is how long a connection may wait on its client.
	Timeout pluginapi.Duration `toml:"timeout"`
}

// Send is how mail goes out: through a mail server that sends it on (a
// smarthost), over submission. With none, nothing is mailed.
type Send struct {
	// Addr is the server's host:port.
	Addr string `toml:"addr"`
	// TLS is "starttls" (port 587, the default), "tls" (465), or "none",
	// for a server on this host alone.
	TLS          string         `toml:"tls"`
	Username     string         `toml:"username"`
	PasswordFile pluginapi.Path `toml:"password_file"`
	// DKIM, if set, signs what is sent: for a server that does not.
	DKIM *DKIM `toml:"dkim"`
}

// DKIM is a key to sign with, published at <selector>._domainkey.<domain>.
type DKIM struct {
	Selector string         `toml:"selector"`
	KeyFile  pluginapi.Path `toml:"key_file"` // PEM, PKCS#8 (ed25519 or RSA) or PKCS#1
}

// Notify is someone told of what comes in: by mail, every message; by a
// webhook or a command, an event, for what came in a while merged.
type Notify struct {
	// On is the events: opened, commented, revised; all if empty.
	On []string `toml:"on"`
	// Kinds is issue, patch, or both if empty.
	Kinds []string `toml:"kinds"`
	// Repos is the repositories' names; all if empty.
	Repos []string `toml:"repos"`

	// One of Mail, Webhook and Exec.
	Mail    string   `toml:"mail"`
	Webhook string   `toml:"webhook"`
	Exec    []string `toml:"exec"`
}

// defaults is the configuration a file leaves as it is.
func defaults() Config {
	return Config{
		MaxSize: 10 << 20,
		SMTP:    SMTP{MaxConnections: 10, MaxTotal: 100, Timeout: pluginapi.Duration(5 * time.Minute)},
		Limits: Limits{
			ThreadMessages: 1000, Patches: 1000, Recipients: 10, Reading: 8, OutboxWorkers: 8, Bounces: 3,
		},
	}
}

// Load reads the configuration file at path. Relative paths in it are of
// its directory.
func Load(path string) (*Config, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	c := defaults()
	dec := toml.NewDecoder(bytes.NewReader(raw))
	dec.DisallowUnknownFields()
	if err := dec.Decode(&c); err != nil {
		var strict *toml.StrictMissingError
		if errors.As(err, &strict) {
			return nil, fmt.Errorf("%s: %s", path, strict.String())
		}
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	c.resolve(filepath.Dir(path))
	if err := c.Validate(); err != nil {
		return nil, fmt.Errorf("%s: %w", path, err)
	}
	return &c, nil
}

// resolve makes the paths relative to dir absolute.
func (c *Config) resolve(dir string) {
	abs := func(p *pluginapi.Path) {
		if *p != "" && !filepath.IsAbs(string(*p)) {
			*p = pluginapi.Path(filepath.Join(dir, string(*p)))
		}
	}
	abs(&c.Data)
	abs(&c.SMTP.TLSCert)
	abs(&c.SMTP.TLSKey)
	if c.Send != nil {
		abs(&c.Send.PasswordFile)
		if c.Send.DKIM != nil {
			abs(&c.Send.DKIM.KeyFile)
		}
	}
}

var events = []string{api.Opened, api.Commented, api.Revised}

// Validate checks the configuration.
func (c *Config) Validate() error {
	c.Domain = strings.ToLower(strings.TrimSuffix(strings.TrimSpace(c.Domain), "."))
	for i, a := range c.Admins {
		c.Admins[i] = strings.ToLower(strings.TrimSpace(a))
	}
	switch {
	case c.Socket == "":
		return errors.New("socket is not set: where sshtash asks, unix:///path")
	case c.Data == "":
		return errors.New("data is not set: where the mail is kept")
	case c.Domain == "" || strings.ContainsAny(c.Domain, "@/ "):
		return fmt.Errorf("domain %q is not a domain", c.Domain)
	case len(c.Admins) == 0:
		return errors.New("admins is empty: the admin's addresses")
	case c.MaxSize <= 0:
		return errors.New("max_size is not positive")
	case c.SMTP.Listen == "" && c.SMTP.LMTP == "":
		return errors.New("smtp has neither listen nor lmtp: no mail would come")
	case (c.SMTP.TLSCert == "") != (c.SMTP.TLSKey == ""):
		return errors.New("smtp: tls_cert and tls_key go together")
	case c.SMTP.MaxConnections < 1:
		return errors.New("smtp.max_connections is under 1")
	case c.SMTP.MaxTotal < c.SMTP.MaxConnections:
		return errors.New("smtp.max_total_connections is under smtp.max_connections")
	case c.SMTP.Timeout <= 0:
		return errors.New("smtp.timeout is not positive")
	}
	l := c.Limits
	for _, n := range []struct {
		name string
		n    int
	}{
		{"thread_messages", l.ThreadMessages}, {"patches", l.Patches}, {"recipients", l.Recipients},
		{"reading", l.Reading}, {"outbox_workers", l.OutboxWorkers}, {"bounces", l.Bounces},
	} {
		if n.n < 1 {
			return fmt.Errorf("limits.%s %d is under 1", n.name, n.n)
		}
	}
	for _, a := range c.Admins {
		if !strings.Contains(a, "@") {
			return fmt.Errorf("admins: %q is not an address", a)
		}
	}
	u, err := url.Parse(c.Socket)
	switch {
	case err != nil || (u.Scheme != "unix" && u.Scheme != "http"):
		return fmt.Errorf("socket %q is not unix:///path (or http://host:port)", c.Socket)
	case u.Scheme == "http" && !loopback(u.Hostname()):
		return fmt.Errorf("socket %q is not on a loopback address: whoever reached it would be the admin; use unix:///path, or http://127.0.0.1:port", c.Socket)
	}
	if s := c.Send; s != nil {
		if s.TLS == "" {
			s.TLS = "starttls"
		}
		switch {
		case s.Addr == "" || !strings.Contains(s.Addr, ":"):
			return fmt.Errorf("send.addr %q is not host:port", s.Addr)
		case !slices.Contains([]string{"starttls", "tls", "none"}, s.TLS):
			return fmt.Errorf("send.tls %q is not starttls, tls or none", s.TLS)
		case (s.Username == "") != (s.PasswordFile == ""):
			return errors.New("send: username and password_file go together")
		case s.DKIM != nil && (s.DKIM.Selector == "" || s.DKIM.KeyFile == ""):
			return errors.New("send.dkim needs selector and key_file")
		}
	}
	for i, n := range c.Notify {
		set := 0
		for _, ok := range []bool{n.Mail != "", n.Webhook != "", len(n.Exec) > 0} {
			if ok {
				set++
			}
		}
		switch {
		case set != 1:
			return fmt.Errorf("notify[%d]: one of mail, webhook and exec", i)
		case n.Mail != "" && c.Send == nil:
			return fmt.Errorf("notify[%d]: mail needs [send]", i)
		case n.Mail != "" && !strings.Contains(n.Mail, "@"):
			return fmt.Errorf("notify[%d]: mail %q is not an address", i, n.Mail)
		}
		if n.Webhook != "" {
			if u, err := url.Parse(n.Webhook); err != nil || (u.Scheme != "http" && u.Scheme != "https") || u.Host == "" {
				return fmt.Errorf("notify[%d]: webhook %q is not an http(s) URL", i, n.Webhook)
			}
		}
		for _, e := range n.On {
			if !slices.Contains(events, e) {
				return fmt.Errorf("notify[%d]: on %q is not one of %s", i, e, strings.Join(events, ", "))
			}
		}
		for _, k := range n.Kinds {
			if k != string(api.Issue) && k != string(api.Patch) {
				return fmt.Errorf("notify[%d]: kinds %q is not issue or patch", i, k)
			}
		}
	}
	return nil
}

// isAdmin reports whether addr is one of the admin's.
func (c *Config) isAdmin(addr string) bool { return slices.Contains(c.Admins, strings.ToLower(addr)) }

// wants reports whether n is told of event, on a thread of kind in the
// repository named repo.
func (n Notify) wants(event string, kind api.Kind, repo string) bool {
	return (len(n.On) == 0 || slices.Contains(n.On, event)) &&
		(len(n.Kinds) == 0 || slices.Contains(n.Kinds, string(kind))) &&
		(len(n.Repos) == 0 || slices.Contains(n.Repos, repo))
}
