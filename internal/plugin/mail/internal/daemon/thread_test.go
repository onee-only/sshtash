// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// threadPage reads a page of thread #1, as anyone or the admin: its
// messages after the one after, if it is set.
func (f *fixture) threadPage(after string, admin bool) (api.Thread, int, int) {
	f.t.Helper()
	q := url.Values{"repo": {"id-proj"}, "num": {"1"}}
	if after != "" {
		q.Set("after", after)
	}
	if admin {
		q.Set("admin", "1")
	}
	rec := httptest.NewRecorder()
	f.d.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, api.PathThread+"?"+q.Encode(), nil))
	var t api.Thread
	size := rec.Body.Len()
	if rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), &t); err != nil {
			f.t.Fatal(err)
		}
	}
	return t, rec.Code, size
}

// TestThreadMessagePages checks a thread's messages are read a page at a time,
// each after the last of the one before, those hidden skipped for all but
// the admin, until there are no more.
func TestThreadMessagePages(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@elsewhere.example>", "Crash", "Message-ID: <a@x>\n", "It crashes.\n"), "proj@forge.example")
	const replies = threadPage + threadPage/2
	for i := range replies {
		f.deliver(f.mail("Bob <bob@elsewhere.example>", "Re: Crash", fmt.Sprintf("Message-ID: <r%d@x>\n", i), fmt.Sprintf("Reply %d.\n", i)), "proj+1@forge.example")
	}
	first, _, _ := f.threadPage("", true)
	hidden := first.Messages[1].ID
	if code := f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 1, Message: hidden, Hidden: api.Unwanted}, nil); code != http.StatusOK {
		t.Fatalf("hide: %d", code)
	}

	for _, admin := range []bool{false, true} {
		var texts []string
		after, pages := "", 0
		for {
			page, code, _ := f.threadPage(after, admin)
			if code != http.StatusOK || len(page.Messages) == 0 || len(page.Messages) > threadPage {
				t.Fatalf("admin %v, page %d: %d, %d messages", admin, pages, code, len(page.Messages))
			}
			if page.Title != "Crash" || page.Address != "proj+1@forge.example" {
				t.Errorf("page %d's thread: %+v", pages, page.Summary)
			}
			pages++
			for _, m := range page.Messages {
				texts = append(texts, strings.TrimSpace(m.Text))
				if m.ID == hidden && !admin {
					t.Error("anyone read the message hidden")
				}
			}
			if !page.More {
				break
			}
			after = page.Messages[len(page.Messages)-1].ID
		}
		want := replies + 1
		if !admin {
			want--
		}
		if pages != 2 || len(texts) != want || texts[0] != "It crashes." || texts[len(texts)-1] != fmt.Sprintf("Reply %d.", replies-1) {
			t.Errorf("admin %v: %d pages, %d messages, %q … %q", admin, pages, len(texts), texts[0], texts[len(texts)-1])
		}
	}
	if _, code, _ := f.threadPage("nothing-of-it", false); code != http.StatusNotFound {
		t.Errorf("after a message not there: %d", code)
	}
}

// TestThreadLarge checks messages too large to page are cut short, read
// whole by themselves, and a page is under a megabyte however its texts
// escape in JSON.
func TestThreadLarge(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@elsewhere.example>", "Crash", "Message-ID: <a@x>\n", "It crashes.\n"), "proj@forge.example")
	// "<" is six bytes in JSON, as \u003c.
	long := strings.Repeat(strings.Repeat("<", 70)+"\n", (shownText*3)/71)
	for i := range 12 {
		f.deliver(f.mail("Bob <bob@elsewhere.example>", "Re: Crash", fmt.Sprintf("Message-ID: <r%d@x>\n", i), long), "proj+1@forge.example")
	}
	var cut api.Message
	after, n := "", 0
	for {
		page, code, size := f.threadPage(after, false)
		if code != http.StatusOK || size > 1<<20 {
			t.Fatalf("a page: %d, %d bytes", code, size)
		}
		if size > threadBudget+shownText*6+4096 {
			t.Errorf("a page of %d bytes, over its budget", size)
		}
		for _, m := range page.Messages {
			n++
			if m.Truncated {
				cut = m
				if len(m.Text) > shownText {
					t.Errorf("cut short to %d bytes", len(m.Text))
				}
			}
		}
		if !page.More {
			break
		}
		after = page.Messages[len(page.Messages)-1].ID
	}
	if n != 13 || cut.ID == "" {
		t.Fatalf("%d messages read, cut short %q", n, cut.ID)
	}
	var whole api.Message
	q := url.Values{"repo": {"id-proj"}, "num": {"1"}, "id": {cut.ID}}
	if code := f.call(http.MethodGet, api.PathMessage+"?"+q.Encode(), nil, &whole); code != http.StatusOK ||
		whole.Truncated || strings.TrimSpace(whole.Text) != strings.TrimSpace(long) {
		t.Errorf("read whole: %d, %d bytes, truncated %v", code, len(whole.Text), whole.Truncated)
	}
	q.Set("id", "nothing-of-it")
	if code := f.call(http.MethodGet, api.PathMessage+"?"+q.Encode(), nil, nil); code != http.StatusNotFound {
		t.Errorf("a message not there: %d", code)
	}
}

// TestUnread checks a message that cannot be read is refused, and kept
// nowhere: it could not be checked against what its repository takes.
func TestUnread(t *testing.T) {
	f := newFixture(t, nil)
	unread := []byte("From: x@elsewhere.example\r\nnot a header at all\r\nSubject: x\r\n\r\nx\r\n")
	for _, a := range []api.Accepts{api.AcceptsAll, api.AcceptsNone} {
		f.accepts("id-proj", a)
		if se := f.refused(unread, "proj@forge.example"); se == nil || se != errUnread {
			t.Errorf("taking %s, refused with %v", a, se)
		}
	}
	if n := f.kept(); n != 0 {
		t.Errorf("kept %d", n)
	}
}

// TestSentAgain checks a message sent again is filed once and kept once;
// and another with its Message-ID, sent first, does not have it dropped.
func TestSentAgain(t *testing.T) {
	f := newFixture(t, nil)
	issue := f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a@example.org>\n", "It crashes.\n")
	f.deliver(issue, "proj@forge.example")
	f.deliver(issue, "proj@forge.example")
	if th, _ := f.thread(true); len(th.Messages) != 1 || f.kept() != 1 {
		t.Errorf("sent again: %d messages, %d kept", len(th.Messages), f.kept())
	}

	// Mallory knows the Message-ID Bob's reply will have, and sends hers
	// with it first.
	reply := func(from, body string) []byte {
		return f.mail(from, "Re: Crash", "Message-ID: <b@example.org>\nIn-Reply-To: <a@example.org>\n", body)
	}
	f.deliver(reply("Mallory <mallory@elsewhere.example>", "Ignore this.\n"), "proj@forge.example")
	f.deliver(reply("Bob <bob@example.org>", "Me too.\n"), "proj@forge.example")
	th, _ := f.thread(true)
	var texts []string
	for _, m := range th.Messages {
		texts = append(texts, strings.TrimSpace(m.Text))
	}
	if len(texts) != 3 || texts[2] != "Me too." || !th.Messages[2].Verified {
		t.Errorf("Bob's reply, its Message-ID taken: %q", texts)
	}
}

// TestThreadFull checks a thread with as many messages as a thread takes
// (limits.thread_messages, set) takes no more, by its number or as a
// reply, the admin's neither, and nothing of what it refused is kept.
func TestThreadFull(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.Limits.ThreadMessages = 5 })
	f.deliver(f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a1@example.org>\n", "It crashes.\n"), "proj@forge.example")
	err := f.d.store.db.Update(func(tx *bolt.Tx) error {
		th, _, err := getThread(tx, "id-proj", 1)
		if err != nil {
			return err
		}
		for len(th.Messages) < 5 {
			th.Messages = append(th.Messages, th.Messages[0])
		}
		return putThread(tx, "id-proj", th)
	})
	if err != nil {
		t.Fatal(err)
	}
	kept := f.kept()
	for i, c := range []struct{ from, to string }{
		{"Bob <bob@example.org>", "proj+1@forge.example"},
		{"Bob <bob@example.org>", "proj@forge.example"},
		{"Admin <admin@example.org>", "proj+1@forge.example"},
	} {
		id := fmt.Sprintf("Message-ID: <b%d@example.org>\nIn-Reply-To: <a1@example.org>\n", i)
		if se := f.refused(f.mail(c.from, "Re: Crash", id, "Me too.\n"), c.to); se == nil || se.Code != 550 || !strings.Contains(se.Message, "#1 has as many messages") {
			t.Errorf("%s to %s: refused with %v", c.from, c.to, se)
		}
	}
	if n := f.kept(); n != kept {
		t.Errorf("kept %d refused", n-kept)
	}
}
