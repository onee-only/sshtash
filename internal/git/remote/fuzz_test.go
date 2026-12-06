// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote

import (
	"net/url"
	"strings"
	"testing"

	"github.com/go-git/go-git/v6/plumbing/transport"
)

// FuzzParseURL checks a URL ParseURL takes is one to show: no credentials
// in it, as read by the transport that dials it or by net/url, and it is to
// where it says.
func FuzzParseURL(f *testing.F) {
	for _, s := range []string{
		"https://github.com/me/x.git", "ssh://git@h:2222/x.git", "git@github.com:me/x.git",
		"https://me:token@github.com/x", "https://h/x.git?token=secret", "ssh://h/x#y", "http://[::1]:80/x",
	} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, raw string) {
		e, err := ParseURL(raw)
		if err != nil {
			return
		}
		u, err := transport.ParseURL(raw)
		if err != nil {
			t.Fatalf("%q was taken, though the transport cannot read it: %v", raw, err)
		}
		if u.Scheme != e.Scheme || u.Hostname() != e.Host || e.Host == "" {
			t.Errorf("%q is to %s://%s, said to be to %+v", raw, u.Scheme, u.Hostname(), e)
		}
		if _, set := u.User.Password(); set || (e.Scheme != "ssh" && u.User != nil) || u.RawQuery != "" || u.Fragment != "" {
			t.Errorf("%q was taken with credentials: %+v", raw, u)
		}
		if std, err := url.Parse(raw); err == nil && strings.Contains(raw, "://") {
			if _, set := std.User.Password(); set || std.RawQuery != "" || std.Fragment != "" {
				t.Errorf("%q was taken, though net/url reads credentials in it: %+v", raw, std)
			}
		}
	})
}
