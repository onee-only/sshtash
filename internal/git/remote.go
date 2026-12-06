// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/http"
	"os"
	"sync/atomic"
	"time"

	"github.com/go-git/go-git/v6/plumbing/client"
	"github.com/go-git/go-git/v6/plumbing/transport"
	xhttp "github.com/go-git/go-git/v6/plumbing/transport/http"
	xssh "github.com/go-git/go-git/v6/plumbing/transport/ssh"
	"github.com/go-git/go-git/v6/plumbing/transport/ssh/knownhosts"
	"github.com/kevinburke/ssh_config"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/plugin/api"
)

// Remotes, and what is told of them, are the API's.
type (
	Remote              = api.Remote
	Auth                = api.Auth
	Endpoint            = api.Endpoint
	UnknownHostError    = api.UnknownHostError
	HostKeyChangedError = api.HostKeyChangedError
)

// HTTPBasic is api.HTTPBasic.
func HTTPBasic(user, password string) Auth { return api.HTTPBasic(user, password) }

// SSHKey is api.SSHKey.
func SSHKey(pem []byte, knownHosts string) (Auth, error) { return api.SSHKey(pem, knownHosts) }

var (
	ErrRemoteURL   = api.ErrRemoteURL
	ErrRemoteEmpty = api.ErrRemoteEmpty
	ErrLocalEmpty  = api.ErrLocalEmpty
)

// ParseRemoteURL checks raw is a Remote's URL, and says where it points. A
// URL with a password in it, or any user for http(s), is refused: the
// credentials are a Remote's Auth, kept apart.
func ParseRemoteURL(raw string) (Endpoint, error) {
	u, err := transport.ParseURL(raw)
	if err != nil {
		return Endpoint{}, fmt.Errorf("%w: %w", ErrRemoteURL, err)
	}
	switch u.Scheme {
	case "https", "http":
		if u.User != nil {
			return Endpoint{}, fmt.Errorf("%w: credentials go apart, not in the URL", ErrRemoteURL)
		}
	case "ssh":
		if _, set := u.User.Password(); set {
			return Endpoint{}, fmt.Errorf("%w: a password goes apart, not in the URL", ErrRemoteURL)
		}
	default:
		return Endpoint{}, fmt.Errorf("%w: %q is not https, http or ssh", ErrRemoteURL, u.Scheme)
	}
	if u.Hostname() == "" {
		return Endpoint{}, fmt.Errorf("%w: no host", ErrRemoteURL)
	}
	if u.Path == "" || u.Path == "/" {
		return Endpoint{}, fmt.Errorf("%w: no repository path", ErrRemoteURL)
	}
	// What a query says may be a token, which the URL, shown, would show.
	if u.RawQuery != "" || u.ForceQuery || u.Fragment != "" {
		return Endpoint{}, fmt.Errorf("%w: a query or a fragment: credentials go apart, not in the URL", ErrRemoteURL)
	}
	return Endpoint{Scheme: u.Scheme, Host: u.Hostname()}, nil
}

// dialTimeout is how long a connection to a remote may take to open.
const dialTimeout = 30 * time.Second

// connection is what one operation on a remote is made with: its client
// options, and how much more may be read.
type connection struct {
	opts []client.Option
	// done lets go of what the connection keeps once it is done with:
	// the idle connections of its HTTP transport, made for it alone.
	done func()

	// left is how many more bytes may be read from the remote, when
	// limited; ErrTooLarge once they are read.
	limited bool
	left    atomic.Int64
}

// connect checks rem, and is the options to reach it with, reading at most
// maxRead bytes from it (0 for no limit).
func connect(rem Remote, maxRead int64) (*connection, error) {
	end, err := ParseRemoteURL(rem.URL)
	if err != nil {
		return nil, err
	}
	c := &connection{limited: maxRead > 0, done: func() {}}
	c.left.Store(maxRead)
	dialer := &net.Dialer{Timeout: dialTimeout}
	dial := func(ctx context.Context, network, addr string) (net.Conn, error) {
		conn, err := dialer.DialContext(ctx, network, addr)
		if err != nil || !c.limited {
			return conn, err
		}
		return &limitedConn{Conn: conn, c: c}, nil
	}
	// No transport but these: not file://, nor git://, whatever a redirect
	// says.
	refuse := client.WithTransport("file", refused{})
	switch end.Scheme {
	case "https", "http":
		var basic *api.BasicAuth
		switch a := rem.Auth.(type) {
		case nil:
		case api.BasicAuth:
			if end.Scheme == "http" {
				return nil, fmt.Errorf("%w: credentials are not sent over plain http", ErrRemoteURL)
			}
			basic = &a
		default:
			return nil, fmt.Errorf("%w: an ssh key for an %s URL", ErrRemoteURL, end.Scheme)
		}
		tlsConf, err := tlsConfig(rem.CABundle)
		if err != nil {
			return nil, err
		}
		tr := &http.Transport{
			Proxy:               http.ProxyFromEnvironment,
			DialContext:         dial,
			TLSClientConfig:     tlsConf,
			TLSHandshakeTimeout: dialTimeout,
			ForceAttemptHTTP2:   true,
			IdleConnTimeout:     dialTimeout,
		}
		hc := &http.Client{Transport: tr}
		c.done = tr.CloseIdleConnections
		c.opts = []client.Option{client.WithHTTPClient(hc), client.WithRedirectPolicy(client.FollowInitialRedirects), refuse}
		if basic != nil {
			c.opts = append(c.opts, client.WithHTTPAuth(&xhttp.BasicAuth{Username: basic.User, Password: basic.Password}))
		}
	case "ssh":
		key, ok := rem.Auth.(api.KeyAuth)
		if !ok {
			return nil, fmt.Errorf("%w: ssh needs an ssh key", ErrRemoteURL)
		}
		tr := xssh.NewTransport(xssh.Options{
			ClientConfig: func(_ context.Context, req *transport.Request) (*gossh.ClientConfig, error) {
				return sshConfig(key, req)
			},
			DialContext:  dial,
			UserSettings: noSSHConfig,
		})
		c.opts = []client.Option{client.WithTransport("ssh", tr), refuse}
	}
	return c, nil
}

// noSSHConfig is ssh settings read from nowhere: a file that is not there
// is an error, so every setting asked for is unset.
func noSSHConfig(context.Context, *transport.Request) (*ssh_config.UserSettings, error) {
	s := &ssh_config.UserSettings{}
	s.ConfigFinder(func() string { return "/nonexistent/sshtash: no ssh_config is read" })
	return s, nil
}

// refused is a transport that is not offered.
type refused struct{}

func (refused) Handshake(context.Context, *transport.Request) (transport.Session, error) {
	return nil, fmt.Errorf("%w: only https, http and ssh are offered", ErrRemoteURL)
}

// tlsConfig trusts the system's certificates, and bundle's.
func tlsConfig(bundle []byte) (*tls.Config, error) {
	conf := &tls.Config{MinVersion: tls.VersionTLS12}
	if len(bundle) == 0 {
		return conf, nil
	}
	pool, err := x509.SystemCertPool()
	if err != nil {
		pool = x509.NewCertPool()
	}
	if !pool.AppendCertsFromPEM(bundle) {
		return nil, errors.New("git: the CA bundle has no certificate")
	}
	conf.RootCAs = pool
	return conf, nil
}

// sshConfig is the ssh client's configuration for req, as key says. A host
// key refused is an UnknownHostError or a HostKeyChangedError, which the
// transport passes on wrapped.
func sshConfig(key api.KeyAuth, req *transport.Request) (*gossh.ClientConfig, error) {
	hostPort := req.URL.Host
	if req.URL.Port() == "" {
		hostPort = net.JoinHostPort(req.URL.Hostname(), "22")
	}
	check := func(string, net.Addr, gossh.PublicKey) error { return &knownhostsUnknown{} }
	var algos []string
	if _, err := os.Stat(key.KnownHosts); err == nil {
		db, err := knownhosts.NewDB(key.KnownHosts)
		if err != nil {
			return nil, fmt.Errorf("git: %s: %w", key.KnownHosts, err)
		}
		check, algos = db.HostKeyCallback(), db.HostKeyAlgorithms(hostPort)
	} else if !errors.Is(err, os.ErrNotExist) {
		return nil, fmt.Errorf("git: %w", err)
	}
	if len(algos) == 0 {
		// Unknown: whichever it has, to be told which. (Left empty, the
		// transport would read the user's known_hosts for them.)
		algos = gossh.SupportedAlgorithms().HostKeys
	}
	user := req.URL.User.Username()
	if user == "" {
		user = xssh.DefaultUsername
	}
	return &gossh.ClientConfig{
		User:              user,
		Auth:              []gossh.AuthMethod{gossh.PublicKeys(key.Signer)},
		HostKeyAlgorithms: algos,
		Timeout:           dialTimeout,
		HostKeyCallback: func(host string, remote net.Addr, k gossh.PublicKey) error {
			err := check(host, remote, k)
			if err == nil {
				return nil
			}
			name := knownhosts.Normalize(hostPort)
			fp := gossh.FingerprintSHA256(k)
			switch {
			case knownhosts.IsHostKeyChanged(err):
				return &HostKeyChangedError{Host: name, Fingerprint: fp}
			case knownhosts.IsHostUnknown(err) || errors.As(err, new(*knownhostsUnknown)):
				return &UnknownHostError{Host: name, Fingerprint: fp, Line: knownhosts.Line([]string{hostPort}, k)}
			}
			return fmt.Errorf("git: %s: %w", name, err)
		},
	}, nil
}

// knownhostsUnknown is every host, while there is no known_hosts file.
type knownhostsUnknown struct{}

func (*knownhostsUnknown) Error() string { return "unknown host" }

// fail is err, an operation's on the remote, said as ErrTooLarge if the
// remote sent more than the limit: the transport says only that reading
// failed.
func (c *connection) fail(err error) error {
	if err != nil && c.limited && c.left.Load() < 0 {
		return fmt.Errorf("%w: the remote sent more than the limit", ErrTooLarge)
	}
	return err
}

// limitedConn is a connection to a remote read from no more than its
// connection's limit, shared by all of them.
type limitedConn struct {
	net.Conn
	c *connection
}

func (l *limitedConn) Read(p []byte) (int, error) {
	if l.c.left.Load() < 0 {
		return 0, ErrTooLarge
	}
	n, err := l.Conn.Read(p)
	if l.c.left.Add(-int64(n)) < 0 {
		return n, ErrTooLarge
	}
	return n, err
}
