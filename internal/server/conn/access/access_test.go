// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package access_test

import (
	"crypto/ed25519"
	"crypto/rand"
	"net/netip"
	"strings"
	"testing"

	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/server/conn/access"
)

// newKey is a fresh public key, and its authorized_keys line.
func newKey(t *testing.T) (gossh.PublicKey, string) {
	t.Helper()
	pub, _, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	key, err := gossh.NewPublicKey(pub)
	if err != nil {
		t.Fatal(err)
	}
	return key, strings.TrimSpace(string(gossh.MarshalAuthorizedKey(key)))
}

func TestAdminKey(t *testing.T) {
	laptop, laptopLine := newKey(t)
	desktop, desktopLine := newKey(t)
	other, _ := newKey(t)
	p, err := access.New([]string{laptopLine + " laptop", `no-pty ` + desktopLine}, nil)
	if err != nil {
		t.Fatal(err)
	}
	if !p.AdminKey(laptop) || !p.AdminKey(desktop) {
		t.Error("an admin key is not the admin's")
	}
	if p.AdminKey(other) || p.AdminKey(nil) {
		t.Error("another key is the admin's")
	}
	if !p.HasAdmin() {
		t.Error("a policy with keys has no admin")
	}
}

func TestAdminAddr(t *testing.T) {
	p, err := access.New(nil, []string{"192.0.2.1", "198.51.100.0/24", "2001:db8::/32", "::ffff:203.0.113.0/120"})
	if err != nil {
		t.Fatal(err)
	}
	for addr, want := range map[string]bool{
		"192.0.2.1":          true,
		"::ffff:192.0.2.1":   true,
		"192.0.2.2":          false,
		"198.51.100.200":     true,
		"198.51.101.1":       false,
		"2001:db8:1::5":      true,
		"2001:db9::1":        false,
		"203.0.113.7":        true,
		"::ffff:203.0.113.7": true,
	} {
		if got := p.AdminAddr(netip.MustParseAddr(addr)); got != want {
			t.Errorf("AdminAddr(%s) = %v, want %v", addr, got, want)
		}
	}
	if p.AdminAddr(netip.Addr{}) {
		t.Error("no address is the admin's")
	}
}

func TestNoAdmin(t *testing.T) {
	key, _ := newKey(t)
	for _, p := range []*access.Policy{nil, {}} {
		if p.HasAdmin() || p.AdminKey(key) || p.AdminAddr(netip.MustParseAddr("127.0.0.1")) {
			t.Errorf("%v has an admin", p)
		}
	}
}

func TestNewRefuses(t *testing.T) {
	_, line := newKey(t)
	for _, c := range []struct {
		keys, addrs []string
		says        string
	}{
		{[]string{"ssh-ed25519 nope"}, nil, "admin_keys[0]"},
		{[]string{line, ""}, nil, "admin_keys[1]"},
		{[]string{line + "\n" + line}, nil, "more than one"},
		{nil, []string{"localhost"}, "admin_addrs[0]"},
		{nil, []string{"10.0.0.0/33"}, "admin_addrs[0]"},
		{nil, []string{"::ffff:0.0.0.0/64"}, "wider"},
		{nil, []string{"10.0.0.1", "0.0.0.0/0"}, "admin_addrs[1]: \"0.0.0.0/0\" is every address"},
		{nil, []string{"::/0"}, "every address"},
		{nil, []string{"::ffff:0:0/96"}, "every address"},
		{nil, []string{"fe80::1%eth0"}, "zone"},
	} {
		if _, err := access.New(c.keys, c.addrs); err == nil || !strings.Contains(err.Error(), c.says) {
			t.Errorf("New(%q, %q) = %v, want an error saying %q", c.keys, c.addrs, err, c.says)
		}
	}
}
