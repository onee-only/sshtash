// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote

import (
	"errors"
	"fmt"
	"io/fs"
	"net"
	"net/url"
	"os"
)

// Listen listens at endpoint, as a daemon does: "unix:///path/to/socket",
// a socket only its user may open, or an http:// URL's host and port. A
// socket left at the path by a daemon that is gone is replaced.
func Listen(endpoint string) (net.Listener, error) {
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
		if fi, err := os.Lstat(path); err == nil && fi.Mode()&fs.ModeSocket != 0 {
			if c, err := net.Dial("unix", path); err == nil {
				_ = c.Close()
				return nil, fmt.Errorf("remote: %s: a daemon is listening there already", path)
			}
			_ = os.Remove(path)
		} else if err == nil {
			return nil, fmt.Errorf("remote: %s is there, and no socket", path)
		} else if !errors.Is(err, fs.ErrNotExist) {
			return nil, fmt.Errorf("remote: %w", err)
		}
		l, err := net.Listen("unix", path)
		if err != nil {
			return nil, fmt.Errorf("remote: %w", err)
		}
		if err := os.Chmod(path, 0o600); err != nil {
			_ = l.Close()
			return nil, fmt.Errorf("remote: %w", err)
		}
		return l, nil
	case "http":
		return net.Listen("tcp", u.Host)
	default:
		return nil, fmt.Errorf("remote: %q is not a unix:// or http:// endpoint", endpoint)
	}
}
