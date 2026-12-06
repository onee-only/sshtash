// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote

import (
	"errors"
	"testing"

	"github.com/onee-only/sshtash/plugin/api"
)

func TestParseURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/me/x.git": "https github.com",
		"http://h:8080/x":             "http h",
		"ssh://git@h:2222/x.git":      "ssh h",
		"git@github.com:me/x.git":     "ssh github.com",
	} {
		if e, err := ParseURL(raw); err != nil || e.Scheme+" "+e.Host != want {
			t.Errorf("%s: %+v, %v", raw, e, err)
		}
	}
	for _, raw := range []string{
		"https://me:token@github.com/x", "https://me@github.com/x", "ssh://me:pw@h/x",
		"file:///etc", "/srv/repo.git", "git://h/x", "https://github.com", "",
		"https://h/x.git?token=secret", "https://h/x.git?", "https://h/x.git#frag",
	} {
		if _, err := ParseURL(raw); !errors.Is(err, api.ErrRemoteURL) {
			t.Errorf("%s: %v, want api.ErrRemoteURL", raw, err)
		}
	}
}
