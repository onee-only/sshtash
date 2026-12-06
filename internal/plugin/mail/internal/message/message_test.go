// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package message_test

import (
	"slices"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/message"
)

func crlf(s string) []byte { return []byte(strings.ReplaceAll(s, "\n", "\r\n")) }

// formatPatch is a mail as git format-patch and send-email write it.
const formatPatch = `From: Bob Builder <Bob@Example.org>
To: proj@forge.example
Subject: [PATCH feature/x v2 2/3] tree: sort directories first
Date: Mon, 2 Nov 2026 10:00:00 +0000
Message-ID: <20261102.2@example.org>
In-Reply-To: <20261102.0@example.org>
References: <20261102.0@example.org>
MIME-Version: 1.0
Content-Type: text/plain; charset=UTF-8
Content-Transfer-Encoding: 8bit

From: Alice Author <alice@example.net>

Directories are listed before files, as most file managers do.

Signed-off-by: Alice Author <alice@example.net>
---
 tree.go | 2 +-
 1 file changed, 1 insertion(+), 1 deletion(-)

diff --git a/tree.go b/tree.go
index 1111111..2222222 100644
--- a/tree.go
+++ b/tree.go
@@ -1,3 +1,3 @@
 package tree
 
-var order = "name"
+var order = "dirs"
-- 
2.47.0
`

func TestParsePatch(t *testing.T) {
	m, err := message.Parse(crlf(formatPatch))
	if err != nil {
		t.Fatal(err)
	}
	if m.From.Addr != "bob@example.org" || m.From.Name != "Bob Builder" {
		t.Errorf("from %+v", m.From)
	}
	if m.MessageID != "20261102.2@example.org" || !slices.Equal(m.InReplyTo, []string{"20261102.0@example.org"}) {
		t.Errorf("ids %q %q", m.MessageID, m.InReplyTo)
	}
	if m.Title != "tree: sort directories first" || m.Reply {
		t.Errorf("title %q reply %v", m.Title, m.Reply)
	}
	p := m.Prefix
	if !p.Patch || p.Version != 2 || p.Index != 2 || p.Total != 3 || !slices.Equal(p.Tags, []string{"feature/x"}) {
		t.Errorf("prefix %+v", p)
	}
	if m.Patch == nil {
		t.Fatal("no patch")
	}
	if m.Patch.Author.Addr != "alice@example.net" {
		t.Errorf("author %+v: the in-body From is the patch's", m.Patch.Author)
	}
	want := "tree: sort directories first\n\nDirectories are listed before files, as most file managers do.\n\nSigned-off-by: Alice Author <alice@example.net>"
	if m.Patch.Message != want {
		t.Errorf("message %q", m.Patch.Message)
	}
	if !strings.HasPrefix(m.Patch.Diff, "diff --git a/tree.go") || strings.Contains(m.Patch.Diff, "2.47.0") || m.Patch.Files != 1 {
		t.Errorf("diff %q (%d files)", m.Patch.Diff, m.Patch.Files)
	}
}

func TestParseCover(t *testing.T) {
	raw := `From: bob@example.org
Subject: [PATCH 0/2] Sort the tree
Message-ID: <c@x>

Two patches.

base-commit: 0123456789abcdef0123456789abcdef01234567
`
	m, err := message.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.Patch == nil || m.Patch.Diff != "" || m.Prefix.Index != 0 || m.Prefix.Total != 2 {
		t.Fatalf("cover %+v %+v", m.Prefix, m.Patch)
	}
	if m.Patch.Base != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("base %q", m.Patch.Base)
	}
}

func TestParseIssue(t *testing.T) {
	raw := `From: "Carol" <carol@example.com>
Subject: Re: Re:  Crash on an empty repository
Message-ID: <i@x>
Auto-Submitted: no

It crashes.
`
	m, err := message.Parse([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.Patch != nil || m.Title != "Crash on an empty repository" || !m.Reply || m.Auto {
		t.Errorf("%+v", m)
	}
	if m.Text != "It crashes.\n" {
		t.Errorf("text %q", m.Text)
	}
	// A PATCH with no diff, and not a cover letter, is no patch.
	m, err = message.Parse([]byte("From: a@b\nSubject: [PATCH] it\n\nno diff here\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.Patch != nil {
		t.Errorf("a patch with no diff: %+v", m.Patch)
	}
}

// TestParseClips checks a subject, and a sender's name, are read no
// longer than MaxField, and not cut within a character.
func TestParseClips(t *testing.T) {
	long := "x" + strings.Repeat("é", 100_000)
	m, err := message.Parse([]byte("From: \"" + long + "\" <carol@example.com>\nSubject: " + long + "\n\nIt crashes.\n"))
	if err != nil {
		t.Fatal(err)
	}
	for name, s := range map[string]string{"subject": m.Subject, "title": m.Title, "name": m.From.Name} {
		if len(s) > message.MaxField || len(s) < message.MaxField-1 || !utf8.ValidString(s) || !strings.HasPrefix(s, "xé") {
			t.Errorf("%s: %d bytes, valid %v", name, len(s), utf8.ValidString(s))
		}
	}
	if m.From.Addr != "carol@example.com" {
		t.Errorf("from %+v", m.From)
	}
}

func TestParseHTMLAndAttachment(t *testing.T) {
	raw := `From: d@example.com
Subject: [PATCH] attached
MIME-Version: 1.0
Content-Type: multipart/mixed; boundary="b"

--b
Content-Type: text/html; charset=utf-8

<html><head><style>p{}</style></head><body><p>Hello &amp; welcome</p><p>line two</p></body></html>
--b
Content-Type: text/x-patch; name="0001-a.patch"
Content-Disposition: attachment; filename="0001-a.patch"

diff --git a/a b/a
new file mode 100644
index 0000000..e69de29
--- /dev/null
+++ b/a
@@ -0,0 +1 @@
+a
--b--
`
	m, err := message.Parse(crlf(raw))
	if err != nil {
		t.Fatal(err)
	}
	if m.Text != "Hello & welcome\nline two" {
		t.Errorf("text %q", m.Text)
	}
	if m.Patch == nil || m.Patch.Files != 1 {
		t.Fatalf("patch %+v", m.Patch)
	}
}

func TestParseAuto(t *testing.T) {
	for _, h := range []string{"Auto-Submitted: auto-replied", "Precedence: bulk", "X-Autoreply: yes"} {
		m, err := message.Parse([]byte("From: a@b\n" + h + "\nSubject: Out of office\n\naway\n"))
		if err != nil || !m.Auto {
			t.Errorf("%s: auto %v, %v", h, m.Auto, err)
		}
	}
}

func TestSubject(t *testing.T) {
	for _, c := range []struct {
		in, title string
		reply     bool
		p         message.Prefix
	}{
		{"plain", "plain", false, message.Prefix{Version: 1}},
		{"[RFC PATCH v3 0/7] x", "x", false, message.Prefix{Patch: true, RFC: true, Version: 3, Total: 7}},
		{"Re: [PATCH] y", "y", true, message.Prefix{Patch: true, Version: 1}},
		{"[proj] [PATCH 1/1] z", "z", false, message.Prefix{Patch: true, Version: 1, Index: 1, Total: 1, Tags: []string{"proj"}}},
		{"[unclosed bracket", "[unclosed bracket", false, message.Prefix{Version: 1}},
	} {
		title, reply, p := message.Subject(c.in)
		if title != c.title || reply != c.reply || p.Patch != c.p.Patch || p.RFC != c.p.RFC || p.Version != c.p.Version ||
			p.Index != c.p.Index || p.Total != c.p.Total || !slices.Equal(p.Tags, c.p.Tags) {
			t.Errorf("%q: %q %v %+v", c.in, title, reply, p)
		}
	}
}

// TestUnknownEncoding checks a mail in a transfer encoding that is not
// known is read still, its body as it is.
func TestUnknownEncoding(t *testing.T) {
	m, err := message.Parse(crlf("From: a@example.org\nSubject: hi\nContent-Transfer-Encoding: x-unknown\n\nas it is\n"))
	if err != nil {
		t.Fatal(err)
	}
	if m.From.Addr != "a@example.org" || m.Subject != "hi" || m.Text != "as it is\n" {
		t.Errorf("read %+v, %q, %q", m.From, m.Subject, m.Text)
	}
}
