// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote

import (
	"errors"
	"fmt"

	gossh "golang.org/x/crypto/ssh"
)

// Remote is a repository elsewhere, to push to or fetch from (see
// git.Push, git.Fetch and git.LsRemote): over https, http or ssh, and
// nothing else. Nothing of the user running sshtash is read for it: no
// ~/.ssh/config, no known_hosts but the one its Auth names, no agent, no
// git credentials.
type Remote struct {
	// URL is the remote's, as git takes it: https://host/path,
	// ssh://user@host/path or user@host:path. It carries no credentials:
	// those are Auth.
	URL string
	// Auth is how sshtash proves itself to the remote: nil for not at all,
	// which ssh does not allow.
	Auth Auth
	// CABundle is PEM certificates trusted for https besides the system's.
	CABundle []byte
}

// Auth is a Remote's credentials: HTTPBasic or SSHKey.
type Auth interface{ isAuth() }

// BasicAuth is HTTPBasic's.
type BasicAuth struct{ User, Password string }

func (BasicAuth) isAuth() {}

// HTTPBasic is a user and password (a token, most often) for https. It is
// sent to the remote's origin alone: a redirect elsewhere goes without it.
// It is never sent over plain http.
func HTTPBasic(user, password string) Auth { return BasicAuth{user, password} }

// KeyAuth is SSHKey's.
type KeyAuth struct {
	Signer     gossh.Signer
	KnownHosts string
}

func (KeyAuth) isAuth() {}

// SSHKey is a private key, in PEM without a passphrase, for ssh; the
// remote's host key is checked against the known_hosts file knownHosts,
// which may not exist yet (no host is known then).
func SSHKey(pem []byte, knownHosts string) (Auth, error) {
	signer, err := gossh.ParsePrivateKey(pem)
	if err != nil {
		return nil, fmt.Errorf("git: the ssh key: %w", err)
	}
	if knownHosts == "" {
		return nil, errors.New("git: an ssh key needs a known_hosts file")
	}
	return KeyAuth{Signer: signer, KnownHosts: knownHosts}, nil
}

// Endpoint is where a remote URL points (see ParseURL).
type Endpoint struct {
	Scheme string // https, http or ssh
	Host   string // the host name, without a port
}

// UnknownHostError is an ssh remote whose host key known_hosts does not
// have. Line is the known_hosts line that trusts it.
type UnknownHostError struct {
	Host        string // as known_hosts names it
	Fingerprint string // SHA256:...
	Line        string
}

func (e *UnknownHostError) Error() string {
	return fmt.Sprintf("git: %s is an unknown host (key %s)", e.Host, e.Fingerprint)
}

// HostKeyChangedError is an ssh remote whose host key is not the one
// known_hosts has for it: another host, or one whose key was changed.
type HostKeyChangedError struct {
	Host        string
	Fingerprint string // the key offered
}

func (e *HostKeyChangedError) Error() string {
	return fmt.Sprintf("git: %s offered the key %s, not the one known_hosts has for it", e.Host, e.Fingerprint)
}

var (
	// ErrRemoteURL is a URL that is no Remote's.
	ErrRemoteURL = errors.New("git: not a remote URL")
	// ErrTooLarge is a remote that sent more than it was to: internal/git
	// says a file over the size asked for with it too.
	ErrTooLarge = errors.New("git: file too large")
)
