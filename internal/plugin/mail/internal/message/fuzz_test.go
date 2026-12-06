// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package message_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/message"
)

// FuzzParse checks a mail anyone may send is read, or refused, and that
// what is read is as Message says: its fields cut to size, its text UTF-8,
// a patch only if its subject says PATCH.
func FuzzParse(f *testing.F) {
	for _, s := range []string{
		formatPatch,
		"From: a@b\r\nSubject: hi\r\n\r\nbody\r\n",
		"From: \"x\" <a@b>\nContent-Type: multipart/alternative; boundary=b\n\n--b\nContent-Type: text/html\n\n<p>hi</p>\n--b--\n",
		"Subject: =?utf-8?b?w7w=?=\nContent-Transfer-Encoding: base64\n\n/w==\n",
	} {
		f.Add([]byte(s))
	}
	f.Fuzz(func(t *testing.T, raw []byte) {
		m, err := message.Parse(raw)
		if err != nil {
			return
		}
		if len(m.Text) > message.MaxText || !utf8.ValidString(m.Text) {
			t.Errorf("Text is %d bytes, valid %v", len(m.Text), utf8.ValidString(m.Text))
		}
		if len(m.Subject) > message.MaxField || len(m.From.Name) > message.MaxField {
			t.Errorf("Subject is %d bytes, From.Name %d", len(m.Subject), len(m.From.Name))
		}
		if m.Patch != nil && !m.Prefix.Patch {
			t.Errorf("a patch, though %q does not say PATCH", m.Subject)
		}
		if title, _, _ := message.Subject(m.Subject); title != m.Title {
			t.Errorf("Title %q, not the subject's %q", m.Title, title)
		}
	})
}

// FuzzSubject checks a subject's title is all it says once its "Re:"s and
// brackets are read: read again, it is itself, with no more of them.
func FuzzSubject(f *testing.F) {
	for _, s := range []string{"[PATCH v2 1/3] x", "Re: [RFC PATCH feature/x] Re: y", "[", "[]] Re:", "AW: SV:Fwd: z"} {
		f.Add(s)
	}
	f.Fuzz(func(t *testing.T, s string) {
		title, _, p := message.Subject(s)
		if again, reply, q := message.Subject(title); again != title || reply || q.Patch || q.RFC || len(q.Tags) != 0 {
			t.Errorf("Subject(%q) = %q, which reads as %q (reply %v, %+v)", s, title, again, reply, q)
		}
		if p.Version < 1 || p.Index < 0 || p.Total < 0 {
			t.Errorf("Subject(%q) prefix %+v", s, p)
		}
		if !strings.Contains(s, title) {
			t.Errorf("Subject(%q) = %q, not in it", s, title)
		}
	})
}
