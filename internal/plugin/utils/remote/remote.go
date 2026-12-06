// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package remote is how a plugin talks to a program of its own, a daemon
// (internal/plugin/<name>/cmd), over HTTP: sshtash always asks, the daemon
// answers.
// Nothing is authenticated: a daemon listens on a Unix socket only sshtash's
// user may open (see Listen), or wherever its operator puts it, at their own
// risk.
//
// What the plugin asks of its daemon is the plugin's to say; this package
// carries it. A daemon has a version (Hello), and tells sshtash of what
// happens in it through a Feed, which sshtash Follows.
package remote

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"strings"
	"time"
)

// ErrUnavailable is a daemon that does not answer; ErrVersion one that
// answers as another plugin, or another version of it.
var (
	ErrUnavailable = errors.New("remote: the daemon is unavailable")
	ErrVersion     = errors.New("remote: the daemon is of another version")
	ErrTooLarge    = errors.New("remote: the daemon's answer is too large")
)

// Client asks a daemon.
type Client struct {
	http        *http.Client
	base        string // the URL paths are joined to
	timeout     time.Duration
	maxResponse int64
}

// Option is a Client's option.
type Option func(*Client)

// WithTimeout is how long a request may take, its answer read included:
// 10 seconds unless said. Follow's waits are longer (see Follow).
func WithTimeout(d time.Duration) Option { return func(c *Client) { c.timeout = d } }

// WithMaxResponse is how large an answer may be: 1 MiB unless said. A
// larger one is ErrTooLarge.
func WithMaxResponse(n int64) Option { return func(c *Client) { c.maxResponse = n } }

// Dial is a Client of the daemon at endpoint: "unix:///path/to/socket", or
// an http:// or https:// URL. It does not connect yet.
func Dial(endpoint string, opts ...Option) (*Client, error) {
	c := &Client{timeout: 10 * time.Second, maxResponse: 1 << 20}
	for _, o := range opts {
		o(c)
	}
	u, err := url.Parse(endpoint)
	if err != nil {
		return nil, fmt.Errorf("remote: %q: %w", endpoint, err)
	}
	switch u.Scheme {
	case "unix":
		path := u.Path
		if path == "" {
			path = u.Opaque
		}
		if path == "" {
			return nil, fmt.Errorf("remote: %q names no socket", endpoint)
		}
		var d net.Dialer
		c.http = &http.Client{Transport: &http.Transport{
			DialContext: func(ctx context.Context, _, _ string) (net.Conn, error) {
				return d.DialContext(ctx, "unix", path)
			},
		}}
		c.base = "http://daemon"
	case "http", "https":
		c.http = &http.Client{Transport: http.DefaultTransport.(*http.Transport).Clone()}
		c.base = strings.TrimSuffix(endpoint, "/")
	default:
		return nil, fmt.Errorf("remote: %q is not a unix://, http:// or https:// endpoint", endpoint)
	}
	return c, nil
}

// Do sends req, for the path req.URL has, to the daemon, within the
// Client's timeout. The answer's body is cut at the largest answer (reading
// past it is ErrTooLarge), and must be closed. A daemon that cannot be
// reached is ErrUnavailable.
func (c *Client) Do(ctx context.Context, req *http.Request) (*http.Response, error) {
	return c.do(ctx, req, c.timeout)
}

func (c *Client) do(parent context.Context, req *http.Request, timeout time.Duration) (*http.Response, error) {
	ctx, cancel := context.WithTimeout(parent, timeout)
	u, err := url.Parse(c.base + req.URL.RequestURI())
	if err != nil {
		cancel()
		return nil, err
	}
	req = req.Clone(ctx)
	req.URL, req.Host = u, u.Host
	resp, err := c.http.Do(req)
	if err != nil {
		cancel()
		if parent.Err() != nil {
			return nil, parent.Err() // given up on, not unavailable
		}
		return nil, errors.Join(ErrUnavailable, err)
	}
	resp.Body = &limited{r: resp.Body, left: c.maxResponse, cancel: cancel}
	return resp, nil
}

// limited is an answer's body, cut at the largest answer, which ends its
// request as it is closed.
type limited struct {
	r      io.ReadCloser
	left   int64
	cancel context.CancelFunc
}

func (l *limited) Read(p []byte) (int, error) {
	if l.left <= 0 {
		// One byte more tells a body just the size from one too large.
		var one [1]byte
		if n, _ := l.r.Read(one[:]); n > 0 {
			return 0, ErrTooLarge
		}
		return 0, io.EOF
	}
	if int64(len(p)) > l.left {
		p = p[:l.left]
	}
	n, err := l.r.Read(p)
	l.left -= int64(n)
	return n, err
}

func (l *limited) Close() error {
	err := l.r.Close()
	l.cancel()
	return err
}

// StatusError is an answer of a status other than 2xx.
type StatusError struct {
	Status int
	Body   string // its start
}

func (e *StatusError) Error() string {
	return fmt.Sprintf("remote: the daemon answered %d %s: %s", e.Status, http.StatusText(e.Status), e.Body)
}

// JSON sends in, if not nil, as JSON to path by method, and decodes the
// answer into out, if not nil. An answer other than 2xx is a *StatusError.
func (c *Client) JSON(ctx context.Context, method, path string, in, out any) error {
	return c.json(ctx, method, path, in, out, c.timeout)
}

func (c *Client) json(ctx context.Context, method, path string, in, out any, timeout time.Duration) error {
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			return err
		}
		body = bytes.NewReader(raw)
	}
	req, err := http.NewRequestWithContext(ctx, method, path, body)
	if err != nil {
		return err
	}
	if in != nil {
		req.Header.Set("Content-Type", "application/json")
	}
	resp, err := c.do(ctx, req, timeout)
	if err != nil {
		return err
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		start, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(start))}
	}
	if out == nil {
		_, err = io.Copy(io.Discard, resp.Body)
		return err
	}
	return json.NewDecoder(resp.Body).Decode(out)
}

// Copy GETs path, and copies the answer's body to w as it comes: of any
// size, and for as long as ctx lasts, not within the Client's timeout. An
// answer other than 2xx is a *StatusError, with nothing written; a daemon
// that cannot be reached is ErrUnavailable.
func (c *Client) Copy(ctx context.Context, path string, w io.Writer) error {
	u, err := url.Parse(c.base + path)
	if err != nil {
		return err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return err
	}
	resp, err := c.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return errors.Join(ErrUnavailable, err)
	}
	defer func() { _ = resp.Body.Close() }()
	if resp.StatusCode < 200 || resp.StatusCode > 299 {
		start, _ := io.ReadAll(io.LimitReader(resp.Body, 512))
		return &StatusError{Status: resp.StatusCode, Body: strings.TrimSpace(string(start))}
	}
	_, err = io.Copy(w, resp.Body)
	return err
}

// hello is a daemon's answer to Hello.
type hello struct {
	Plugin   string `json:"plugin"`
	Protocol int    `json:"protocol"`
}

// HelloPath is where a daemon answers Hello.
const HelloPath = "/v1/hello"

// Hello asks the daemon which plugin's it is, and at which protocol: a
// daemon of another than plugin, or at another than protocol, is
// ErrVersion.
func (c *Client) Hello(ctx context.Context, plugin string, protocol int) error {
	var h hello
	if err := c.JSON(ctx, http.MethodGet, HelloPath, nil, &h); err != nil {
		return err
	}
	if h.Plugin != plugin || h.Protocol != protocol {
		return fmt.Errorf("%w: it is %s at protocol %d, not %s at %d", ErrVersion, h.Plugin, h.Protocol, plugin, protocol)
	}
	return nil
}

// HelloHandler answers Hello as plugin's daemon at protocol.
func HelloHandler(plugin string, protocol int) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(hello{Plugin: plugin, Protocol: protocol})
	})
}
