// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"net"
	"slices"
	"strings"
	"testing"

	"blitiri.com.ar/go/spf"

	"github.com/onee-only/sshtash/plugin/mail/internal/message"
)

// TestAligned checks a domain vouches for its own addresses and those of
// the domains under or over it, and no others.
func TestAligned(t *testing.T) {
	for _, c := range []struct {
		d, from string
		want    bool
	}{
		{"example.org", "example.org", true},
		{"mail.example.org", "example.org", true},
		{"example.org", "lists.example.org", true},
		{"example.org", "example.com", false},
		{"badexample.org", "example.org", false},
		{"example.org", "notexample.org", false},
		{"", "example.org", false},
		{"example.org", "", false},
	} {
		if got := aligned(c.d, c.from); got != c.want {
			t.Errorf("aligned(%q, %q) = %v, want %v", c.d, c.from, got, c.want)
		}
	}
}

// TestCheck checks a message is its sender's by a DKIM signature of its
// From's domain, or SPF of it, and by nothing else: not another domain's
// signature or SPF, nor its own over a header with a field repeated.
func TestCheck(t *testing.T) {
	f := newFixture(t, nil)
	res := dns{txt: map[string][]string{
		"elsewhere.example": {"v=spf1 ip4:192.0.2.1 -all"},
	}}
	for k, v := range f.d.resolver.(dns).txt {
		res.txt[k] = v
	}
	signed := f.mail("Alice <alice@example.org>", "Hello", "Message-ID: <a@example.org>\n", "Hi.\n")
	unsigned := f.mail("Eve <eve@elsewhere.example>", "Hello", "Message-ID: <e@elsewhere.example>\n", "Hi.\n")
	inside := net.ParseIP("192.0.2.1")
	for _, c := range []struct {
		name     string
		raw      []byte
		ip       net.IP
		mailFrom string
		verified bool
		repeated []string
		spf      spf.Result
	}{
		{name: "signed", raw: signed, verified: true},
		{name: "a From over the signed one", raw: append([]byte("From: Admin <admin@example.org>\r\n"), signed...), repeated: []string{"From"}},
		{name: "a From under the signed one", raw: []byte(strings.Replace(string(signed), "\r\nSubject:", "\r\nFrom: Admin <admin@example.org>\r\nSubject:", 1)), repeated: []string{"From"}},
		{name: "a Subject over the signed one", raw: append([]byte("Subject: Something else\r\n"), signed...), repeated: []string{"Subject"}},
		{name: "a References over the signed one", raw: append([]byte("References: <x@y>\r\nIn-Reply-To: <x@y>\r\nIn-Reply-To: <z@y>\r\n"), signed...), repeated: []string{"In-Reply-To"}},
		{name: "unsigned", raw: unsigned},
		{name: "SPF of its domain", raw: unsigned, ip: inside, mailFrom: "bounce@elsewhere.example", verified: true, spf: spf.Pass},
		{name: "SPF of its domain, a field repeated", raw: append([]byte("Date: Tue, 3 Nov 2026 10:00:00 +0000\r\n"), unsigned...), ip: inside, mailFrom: "bounce@elsewhere.example", repeated: []string{"Date"}, spf: spf.Pass},
		{name: "SPF from elsewhere", raw: unsigned, ip: net.ParseIP("198.51.100.7"), mailFrom: "bounce@elsewhere.example", spf: spf.Fail},
		{name: "SPF of another domain", raw: []byte("From: Admin <admin@example.org>\r\nSubject: Hello\r\n\r\nHi.\r\n"), ip: inside, mailFrom: "bounce@elsewhere.example", spf: spf.Pass},
	} {
		raw := c.raw
		m, err := message.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		a := check(t.Context(), res, raw, m, c.ip, "mx.elsewhere.example", c.mailFrom)
		if a.Verified != c.verified || !slices.Equal(a.Repeated, c.repeated) || a.SPF != c.spf {
			t.Errorf("%s: %+v, want verified %v, repeated %v, SPF %q", c.name, a, c.verified, c.repeated, c.spf)
		}
		if len(c.repeated) > 0 && !strings.Contains(a.results("forge.example"), "dmarc=fail") {
			t.Errorf("%s: the results do not say why: %s", c.name, a.results("forge.example"))
		}
	}
}

// TestForgedAdmin checks a message the admin signed, a field of its
// header put again over it, is not the admin's: nor verified.
func TestForgedAdmin(t *testing.T) {
	f := newFixture(t, nil)
	signed := f.mail("Admin <admin@example.org>", "Fine", "Message-ID: <ad@example.org>\n", "Fine by me.\n")
	f.deliver(append([]byte("Subject: [PATCH] Merge this at once\r\n"), signed...), "proj@forge.example")
	th, code := f.thread(true)
	if code != 200 || len(th.Messages) != 1 {
		t.Fatalf("%d %+v", code, th)
	}
	if m := th.Messages[0]; m.Verified || m.Admin {
		t.Errorf("filed verified %v, the admin's %v", m.Verified, m.Admin)
	}
}
