// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"net"
	"slices"
	"strings"
	"testing"

	"blitiri.com.ar/go/spf"
	"github.com/emersion/go-msgauth/dkim"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/message"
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
		{"", "", false},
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
		"elsewhere.example":    {"v=spf1 ip4:192.0.2.1 -all"},
		"mx.elsewhere.example": {"v=spf1 ip4:192.0.2.1 -all"},
	}}
	for k, v := range f.d.resolver.(dns).txt {
		res.txt[k] = v
	}
	signed := f.mail("Alice <alice@example.org>", "Hello", "Message-ID: <a@example.org>\n", "Hi.\n")
	unsigned := f.mail("Eve <eve@elsewhere.example>", "Hello", "Message-ID: <e@elsewhere.example>\n", "Hi.\n")
	inside := net.ParseIP("192.0.2.1")
	// Eve's message, signed by example.org: a signature, but not of hers.
	var vouched bytes.Buffer
	if err := dkim.Sign(&vouched, bytes.NewReader(unsigned), &dkim.SignOptions{Domain: "example.org", Selector: "s", Signer: f.key}); err != nil {
		t.Fatal(err)
	}
	adminUnsigned := []byte("From: Admin <admin@example.org>\r\nSubject: Hello\r\n\r\nHi.\r\n")
	for _, c := range []struct {
		name     string
		raw      []byte
		ip       net.IP
		mailFrom string
		verified bool
		repeated []string
		spf      spf.Result
		temp     string // the record whose lookup fails for now
		isTemp   bool
	}{
		{name: "signed", raw: signed, verified: true},
		{name: "a From over the signed one", raw: append([]byte("From: Admin <admin@example.org>\r\n"), signed...), repeated: []string{"From"}},
		{name: "a From under the signed one", raw: []byte(strings.Replace(string(signed), "\r\nSubject:", "\r\nFrom: Admin <admin@example.org>\r\nSubject:", 1)), repeated: []string{"From"}},
		{name: "a Subject over the signed one", raw: append([]byte("Subject: Something else\r\n"), signed...), repeated: []string{"Subject"}},
		{name: "a References over the signed one", raw: append([]byte("References: <x@y>\r\nIn-Reply-To: <x@y>\r\nIn-Reply-To: <z@y>\r\n"), signed...), repeated: []string{"In-Reply-To"}},
		{name: "unsigned", raw: unsigned},
		{name: "signed by another domain", raw: vouched.Bytes()},
		{name: "SPF of its HELO, no MAIL FROM", raw: unsigned, ip: inside, verified: true, spf: spf.Pass},
		{name: "SPF of another's HELO, no MAIL FROM", raw: adminUnsigned, ip: inside, spf: spf.Pass},
		{name: "SPF of its domain", raw: unsigned, ip: inside, mailFrom: "bounce@elsewhere.example", verified: true, spf: spf.Pass},
		{name: "SPF of its domain, a field repeated", raw: append([]byte("Date: Tue, 3 Nov 2026 10:00:00 +0000\r\n"), unsigned...), ip: inside, mailFrom: "bounce@elsewhere.example", repeated: []string{"Date"}, spf: spf.Pass},
		{name: "SPF from elsewhere", raw: unsigned, ip: net.ParseIP("198.51.100.7"), mailFrom: "bounce@elsewhere.example", spf: spf.Fail},
		{name: "SPF of another domain", raw: adminUnsigned, ip: inside, mailFrom: "bounce@elsewhere.example", spf: spf.Pass},
		{name: "its key not looked up", raw: signed, temp: "s._domainkey.example.org", isTemp: true},
		{name: "its key not looked up, SPF of its domain", raw: unsigned, ip: inside, mailFrom: "bounce@elsewhere.example", verified: true, spf: spf.Pass, temp: "s._domainkey.example.org"},
		{name: "its SPF not looked up", raw: unsigned, ip: inside, mailFrom: "bounce@elsewhere.example", spf: spf.TempError, temp: "elsewhere.example", isTemp: true},
		{name: "another's SPF not looked up", raw: signed, ip: inside, mailFrom: "bounce@elsewhere.example", verified: true, spf: spf.TempError, temp: "elsewhere.example"},
		{name: "another's SPF not looked up, unsigned", raw: adminUnsigned, ip: inside, mailFrom: "bounce@elsewhere.example", spf: spf.TempError, temp: "elsewhere.example"},
	} {
		raw := c.raw
		m, err := message.Parse(raw)
		if err != nil {
			t.Fatalf("%s: %v", c.name, err)
		}
		res.temp = map[string]bool{c.temp: c.temp != ""}
		a := check(t.Context(), res, raw, m, c.ip, "mx.elsewhere.example", c.mailFrom)
		if a.Verified != c.verified || !slices.Equal(a.Repeated, c.repeated) || a.SPF != c.spf || a.Temp != c.isTemp {
			t.Errorf("%s: %+v, want verified %v, repeated %v, SPF %q, temp %v", c.name, a, c.verified, c.repeated, c.spf, c.isTemp)
		}
		if c.name == "signed by another domain" && !slices.Equal(a.DKIM, []string{"example.org"}) {
			t.Errorf("%s: the signature was not found: %+v", c.name, a)
		}
		if len(c.repeated) > 0 && !strings.Contains(a.results("forge.example"), "dmarc=fail") {
			t.Errorf("%s: the results do not say why: %s", c.name, a.results("forge.example"))
		}
	}
}

// TestCheckSPFLookups checks SPF of a domain whose record names its
// servers by their addresses, its mail servers, or another domain's record:
// a sender is its domain's from where those are, and from nowhere else; and
// a lookup that fails for now is not known either way.
func TestCheckSPFLookups(t *testing.T) {
	base := dns{
		txt: map[string][]string{
			"a.example":        {"v=spf1 a:out.a.example -all"},
			"mx.example":       {"v=spf1 mx -all"},
			"include.example":  {"v=spf1 include:a.example -all"},
			"redirect.example": {"v=spf1 redirect=mx.example"},
			"exists.example":   {"v=spf1 exists:%{i}.allow.exists.example -all"},
		},
		ip: map[string][]string{
			"out.a.example":                   {"192.0.2.10", "2001:db8::10"},
			"mail1.mx.example":                {"192.0.2.20"},
			"mail2.mx.example":                {"192.0.2.21"},
			"192.0.2.30.allow.exists.example": {"127.0.0.2"},
		},
		mx: map[string][]string{"mx.example": {"mail1.mx.example", "mail2.mx.example"}},
	}
	for _, c := range []struct {
		domain, ip, temp string
		want             spf.Result
	}{
		{"a.example", "192.0.2.10", "", spf.Pass},
		{"a.example", "2001:db8::10", "", spf.Pass},
		{"a.example", "192.0.2.11", "", spf.Fail},
		{"a.example", "192.0.2.10", "out.a.example", spf.TempError},
		{"mx.example", "192.0.2.21", "", spf.Pass},
		{"mx.example", "192.0.2.10", "", spf.Fail},
		{"mx.example", "192.0.2.20", "mx.example", spf.TempError},
		{"mx.example", "192.0.2.20", "mail1.mx.example", spf.TempError},
		{"include.example", "192.0.2.10", "", spf.Pass},
		{"include.example", "192.0.2.20", "", spf.Fail},
		{"redirect.example", "192.0.2.20", "", spf.Pass},
		{"redirect.example", "192.0.2.10", "", spf.Fail},
		{"exists.example", "192.0.2.30", "", spf.Pass},
		{"exists.example", "192.0.2.31", "", spf.Fail},
	} {
		from := "bounce@" + c.domain
		raw := []byte("From: Sender <" + from + ">\r\nSubject: Hello\r\n\r\nHi.\r\n")
		m, err := message.Parse(raw)
		if err != nil {
			t.Fatal(err)
		}
		r := base
		r.temp = map[string]bool{c.temp: c.temp != ""}
		a := check(t.Context(), r, raw, m, net.ParseIP(c.ip), "helo.example", from)
		if a.SPF != c.want || a.Verified != (c.want == spf.Pass) || a.Temp != (c.want == spf.TempError) {
			t.Errorf("%s from %s, %q failing: %+v, want SPF %q", c.domain, c.ip, c.temp, a, c.want)
		}
	}
}

// TestForgedAdmin checks a message the admin signed, a field of its
// header put again over it, is not the admin's: nor verified, nor taken
// by a repository that takes nothing but the admin's.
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

	f.accepts("id-proj", api.AcceptsNone)
	again := f.mail("Admin <admin@example.org>", "Again", "Message-ID: <ad2@example.org>\n", "Fine by me.\n")
	if se := f.refused(append([]byte("Subject: [PATCH] Merge this too\r\n"), again...), "proj@forge.example"); se == nil || se.Code/100 != 5 {
		t.Errorf("taken by a repository that takes nothing: %v", se)
	}
	if se := f.refused(again, "proj@forge.example"); se != nil {
		t.Errorf("the admin's own refused: %v", se)
	}
}

// TestVerifyLater checks a message whose sender's key could not be looked
// up for now is put off (451), and kept nowhere, and taken, verified, as
// it is sent again once it can be.
func TestVerifyLater(t *testing.T) {
	f := newFixture(t, nil)
	good := f.d.resolver.(dns)
	raw := f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a@example.org>\n", "It crashes.\n")
	f.d.resolver = dns{txt: good.txt, temp: map[string]bool{"s._domainkey.example.org": true}}
	if se := f.refused(raw, "proj@forge.example"); se == nil || se.Code != 451 {
		t.Fatalf("refused with %v, want 451", se)
	}
	if n := f.kept(); n != 0 {
		t.Fatalf("kept %d put off", n)
	}
	f.d.resolver = good
	f.deliver(raw, "proj@forge.example")
	if th, code := f.thread(true); code != 200 || len(th.Messages) != 1 || !th.Messages[0].Verified {
		t.Errorf("sent again: %d %+v", code, th)
	}
}
