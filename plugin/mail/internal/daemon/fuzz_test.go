// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"regexp"
	"strings"
	"testing"
)

// unquoted is an mboxrd message's body as a reader reads it back: a ">"
// off each line quoted.
var unquoted = regexp.MustCompile(`(?m)^>(>*From )`)

// FuzzMboxrd checks a message anyone may send, written to an mboxrd, is
// one message of it, whatever its header and body say: no line of it but
// the first is a separator, and its body reads back as it was sent.
func FuzzMboxrd(f *testing.F) {
	for _, s := range [][2]string{
		{"From: a@b\r\nSubject: s", "hi\r\nFrom me\r\n>From you\r\n"},
		{"From: a@b\r\nX-Folded: a\r\n From b", "From "},
		{"Subject: x", ">>From \n\nFrom"},
	} {
		f.Add(s[0], s[1])
	}
	f.Fuzz(func(t *testing.T, header, body string) {
		var b bytes.Buffer
		if err := writeMboxMessage(&b, []byte(header+"\r\n\r\n"+body), true); err == nil {
			for i, line := range strings.Split(b.String(), "\n") {
				if i > 0 && strings.HasPrefix(line, "From ") {
					t.Fatalf("line %d of %q is a separator", i, b.String())
				}
			}
		}

		b.Reset()
		if err := writeMboxMessage(&b, []byte("Subject: s\r\n\r\n"+body), true); err != nil {
			t.Fatal(err)
		}
		_, got, ok := strings.Cut(strings.TrimPrefix(b.String(), fromLine), "\n\n")
		if !ok {
			t.Fatalf("no body in %q", b.String())
		}
		want := strings.ReplaceAll(body, "\r\n", "\n")
		if !strings.HasSuffix(want, "\n") {
			want += "\n"
		}
		if got = unquoted.ReplaceAllString(got, "$1"); got != want+"\n" {
			t.Fatalf("body %q reads back as %q", want, got)
		}
	})
}
