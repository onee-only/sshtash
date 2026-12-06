// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package access decides who a client is. sshtash is a personal forge: it
// has one admin, who may do anything, and everyone else is anonymous, and
// may only read what is public.
//
// A client is the admin when it authenticated with one of the admin's keys,
// or when it connects from one of the admin's addresses; either is enough.
package access

import (
	"fmt"
	"net/netip"

	gossh "golang.org/x/crypto/ssh"
)

// Policy is who the admin is: their public keys, and the addresses they
// connect from. Its zero value has no admin. It is safe for concurrent use.
type Policy struct {
	keys  []gossh.PublicKey
	addrs []netip.Prefix
}

// New is the policy whose admin has keys, each a line of an authorized_keys
// file ("ssh-ed25519 AAAA... laptop"), and connects from addrs, each an IP
// address or a CIDR prefix ("192.168.0.0/24").
func New(keys, addrs []string) (*Policy, error) {
	p := &Policy{}
	for i, line := range keys {
		key, err := ParseKey(line)
		if err != nil {
			return nil, fmt.Errorf("admin_keys[%d]: %w", i, err)
		}
		p.keys = append(p.keys, key)
	}
	for i, s := range addrs {
		prefix, err := ParseAddr(s)
		if err != nil {
			return nil, fmt.Errorf("admin_addrs[%d]: %w", i, err)
		}
		p.addrs = append(p.addrs, prefix)
	}
	return p, nil
}

// ParseKey reads a public key written as a line of an authorized_keys file.
func ParseKey(line string) (gossh.PublicKey, error) {
	key, _, _, rest, err := gossh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		return nil, fmt.Errorf("%q is not a public key: %w", line, err)
	}
	if len(rest) > 0 {
		return nil, fmt.Errorf("%q is more than one public key", line)
	}
	return key, nil
}

// ParseAddr reads an IP address ("192.0.2.1", the one address) or a CIDR
// prefix ("192.0.2.0/24"). An IPv4 address mapped into IPv6 is taken as the
// IPv4 one.
//
// A prefix of every address ("0.0.0.0/0", "::/0") is refused: it would make
// everyone the admin. So is an address with a zone ("fe80::1%eth0"), which
// the address would match on every interface regardless.
func ParseAddr(s string) (netip.Prefix, error) {
	if prefix, err := netip.ParsePrefix(s); err == nil {
		if prefix.Addr().Is4In6() {
			bits := prefix.Bits() - 96
			if bits < 0 {
				return netip.Prefix{}, fmt.Errorf("%q is wider than the IPv4 addresses it maps", s)
			}
			prefix = netip.PrefixFrom(prefix.Addr().Unmap(), bits)
		}
		if prefix.Bits() == 0 {
			return netip.Prefix{}, fmt.Errorf("%q is every address: everyone would be the admin", s)
		}
		return prefix.Masked(), nil
	}
	addr, err := netip.ParseAddr(s)
	if err != nil {
		return netip.Prefix{}, fmt.Errorf("%q is not an IP address or a CIDR prefix", s)
	}
	if addr.Zone() != "" {
		return netip.Prefix{}, fmt.Errorf("%q has a zone, which is not matched: leave it out", s)
	}
	addr = addr.Unmap()
	return netip.PrefixFrom(addr, addr.BitLen()), nil
}

// HasAdmin reports whether anyone can be the admin: whether the policy has
// a key or an address.
func (p *Policy) HasAdmin() bool {
	return p != nil && (len(p.keys) > 0 || len(p.addrs) > 0)
}

// AdminKey reports whether key is one of the admin's.
func (p *Policy) AdminKey(key gossh.PublicKey) bool {
	if p == nil || key == nil {
		return false
	}
	for _, k := range p.keys {
		if k.Type() == key.Type() && string(k.Marshal()) == string(key.Marshal()) {
			return true
		}
	}
	return false
}

// AdminAddr reports whether addr is one the admin connects from.
func (p *Policy) AdminAddr(addr netip.Addr) bool {
	if p == nil || !addr.IsValid() {
		return false
	}
	addr = addr.Unmap()
	for _, prefix := range p.addrs {
		if prefix.Contains(addr) {
			return true
		}
	}
	return false
}

// Viewer is who is looking at a screen.
type Viewer struct {
	// Admin is whether it is the admin: anyone else may see public
	// repositories only, and nothing of the private ones.
	Admin bool
}
