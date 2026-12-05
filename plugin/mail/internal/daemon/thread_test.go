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

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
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

