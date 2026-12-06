// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"context"
	"net"
	"strings"
	"time"

	"blitiri.com.ar/go/spf"
	"github.com/emersion/go-msgauth/dkim"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/message"
)

// verifyTimeout is how long the DNS is given to say whether a message is
// its sender's.
const verifyTimeout = 20 * time.Second

// resolver is the DNS, as DKIM and SPF ask it; net.DefaultResolver unless
// a test says.
type resolver interface {
	spf.DNSResolver
}

// auth is what DKIM and SPF said of a message.
type auth struct {
	// DKIM is the domains whose signatures of it are good.
	DKIM []string
	// SPF is what SPF said of where it came from, "" if not asked (over
	// LMTP, where it came from is the mail server's).
	SPF       spf.Result
	SPFDomain string
	// Verified is whether one of them is for the domain of its From: it
	// is its sender's, as DMARC would have it.
	Verified bool
	// Repeated are the fields its header has more than once, that should
	// be there once (see message.Message.Repeated): with any, it is not
	// Verified, whatever its signatures.
	Repeated []string
	// Temp is whether a lookup that could have Verified it failed for now
	// (a DNS temperror): it is not known not to be its sender's.
	Temp bool
}

// check checks the message raw, read as m, came from its sender: by its
// DKIM signatures, and, if ip is not nil, by SPF of where it came from. A
// message with a field repeated is not its sender's: a signature is of
// the last of a field, and it is the first that is read.
func check(ctx context.Context, r resolver, raw []byte, m *message.Message, ip net.IP, helo, mailFrom string) auth {
	ctx, cancel := context.WithTimeout(ctx, verifyTimeout)
	defer cancel()
	a := auth{Repeated: m.Repeated}
	fromDomain := message.Domain(m.From.Addr)

	verifications, _ := dkim.VerifyWithOptions(bytes.NewReader(raw), &dkim.VerifyOptions{
		LookupTXT:        func(domain string) ([]string, error) { return r.LookupTXT(ctx, domain) },
		MaxVerifications: 5,
	})
	for _, v := range verifications {
		d := strings.ToLower(v.Domain)
		switch {
		case v.Err == nil:
			a.DKIM = append(a.DKIM, d)
			if aligned(d, fromDomain) {
				a.Verified = true
			}
		case dkim.IsTempFail(v.Err) && aligned(d, fromDomain):
			a.Temp = true
		}
	}

	if ip != nil {
		a.SPFDomain = message.Domain(mailFrom)
		if mailFrom == "" {
			a.SPFDomain = strings.ToLower(helo)
		}
		a.SPF, _ = spf.CheckHostWithSender(ip, helo, mailFrom, spf.WithContext(ctx), spf.WithResolver(r))
		switch {
		case a.SPF == spf.Pass && aligned(a.SPFDomain, fromDomain):
			a.Verified = true
		case a.SPF == spf.TempError && aligned(a.SPFDomain, fromDomain):
			a.Temp = true
		}
	}
	if len(a.Repeated) > 0 {
		a.Verified = false
	}
	if a.Verified || len(a.Repeated) > 0 {
		a.Temp = false // known either way
	}
	return a
}

// aligned reports whether the domain d vouches for from, as DMARC's relaxed
// alignment would: the same, or one under the other.
func aligned(d, from string) bool {
	if d == "" || from == "" {
		return false
	}
	return d == from || strings.HasSuffix(from, "."+d) || strings.HasSuffix(d, "."+from)
}

// results is the Authentication-Results header the daemon records of a.
func (a auth) results(domain string) string {
	var parts []string
	if len(a.DKIM) == 0 {
		parts = append(parts, "dkim=none")
	}
	for _, d := range a.DKIM {
		parts = append(parts, "dkim=pass header.d="+d)
	}
	if a.SPF != "" {
		parts = append(parts, "spf="+string(a.SPF)+" smtp.mailfrom="+a.SPFDomain)
	}
	if len(a.Repeated) > 0 {
		parts = append(parts, "dmarc=fail reason=\"repeated "+strings.Join(a.Repeated, ", ")+"\"")
	}
	return domain + "; " + strings.Join(parts, "; ")
}
