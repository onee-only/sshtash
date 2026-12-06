// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"regexp"
	"slices"
	"strings"
	"sync"
	"testing"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// forged is a message from from, as f.mail writes it, but signed by no
// one: one anyone could have sent, of any address.
func (f *fixture) forged(from, subject, headers, body string) []byte {
	return fmt.Appendf(nil, "From: %s\r\nTo: proj@forge.example\r\nSubject: %s\r\nDate: Mon, 2 Nov 2026 10:00:00 +0000\r\n%s\r\n%s",
		from, subject, strings.ReplaceAll(headers, "\n", "\r\n"), strings.ReplaceAll(body, "\n", "\r\n"))
}

// TestCcNotSubscribed checks whom a message copies are not mailed it, nor
// what comes after: they had it from its sender, and have the rest by
// writing to the thread themselves.
func TestCcNotSubscribed(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a1@example.org>\nCc: carol@example.org, dan@elsewhere.example\n", "It crashes.\n"), "proj@forge.example")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org"}) {
		t.Errorf("the opening went to %v, want alice's notice alone", got)
	}
	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash", "Message-ID: <b1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Me too.\n"), "proj@forge.example")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org"}) {
		t.Errorf("the reply went to %v, want alice alone", got)
	}
	// Carol writes, and is mailed what comes next.
	f.deliver(f.mail("Carol <carol@example.org>", "Re: Crash", "Message-ID: <c1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Here too.\n"), "proj@forge.example")
	f.flush()
	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash", "Message-ID: <b2@example.org>\nIn-Reply-To: <a1@example.org>\n", "Fixed?\n"), "proj@forge.example")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org", "carol@example.org"}) {
		t.Errorf("after carol wrote, mailed %v", got)
	}
}

// TestSeriesIsItsAuthors checks only a series' author, as sure of who they
// are as the series' first message was, or the admin, revises it: anyone
// else's patch to it is a comment on it, and a version not sent as a reply
// a thread of its own.
func TestSeriesIsItsAuthors(t *testing.T) {
	f := newFixture(t, nil)
	bob := "Bob <bob@example.org>"
	f.deliver(f.mail(bob, "[PATCH] one", "Message-ID: <s1@example.org>\n", patchBody("First.")), "proj@forge.example")
	versions := func() []api.Version {
		t.Helper()
		th, code := f.thread(true)
		if code != http.StatusOK {
			t.Fatalf("GET thread: %d", code)
		}
		return th.Versions
	}

	// Mallory's, verified, in reply; and Bob's address forged.
	f.deliver(f.mail("Mallory <mallory@example.org>", "[PATCH v2] one", "Message-ID: <m2@example.org>\nIn-Reply-To: <s1@example.org>\n", patchBody("Mine.")), "proj@forge.example")
	f.deliver(f.forged(bob, "[PATCH v3] one", "Message-ID: <m3@example.org>\nIn-Reply-To: <s1@example.org>\n", patchBody("Forged.")), "proj@forge.example")
	if v := versions(); len(v) != 1 {
		t.Errorf("versions %+v, want v1 alone", v)
	}
	th, code := f.thread(true)
	if code != http.StatusOK || th.Comments != 2 || len(th.Messages) != 3 || th.Messages[1].Kind != api.Comment || th.Messages[2].Kind != api.Comment {
		t.Errorf("comments %d, messages %+v", th.Comments, th.Messages)
	}
	// Forged, not as a reply: a thread of its own.
	f.deliver(f.forged(bob, "[PATCH v4] one", "Message-ID: <m4@example.org>\n", patchBody("Forged again.")), "proj@forge.example")
	if l := f.list(api.Patch, true); len(l) != 2 || len(versions()) != 1 {
		t.Errorf("patches %+v, versions %+v", l, versions())
	}

	// Bob's own, and the admin's.
	f.deliver(f.mail(bob, "[PATCH v2] one", "Message-ID: <s2@example.org>\nIn-Reply-To: <s1@example.org>\n", patchBody("Again.")), "proj@forge.example")
	f.deliver(f.mail("Admin <admin@example.org>", "[PATCH v3] one", "Message-ID: <x3@example.org>\nIn-Reply-To: <s1@example.org>\n", patchBody("Fixed up.")), "proj@forge.example")
	if v := versions(); len(v) != 3 {
		t.Errorf("versions %+v, want v1 to v3", v)
	}

	// A series opened unverified is as sure of its author as any message
	// of its address.
	f.deliver(f.forged("Eve <eve@elsewhere.example>", "[PATCH] two", "Message-ID: <e1@elsewhere.example>\n", patchBody("Hers.")), "proj@forge.example")
	f.deliver(f.forged("Eve <eve@elsewhere.example>", "[PATCH v2] two", "Message-ID: <e2@elsewhere.example>\nIn-Reply-To: <e1@elsewhere.example>\n", patchBody("Hers again.")), "proj@forge.example")
	var eve api.Thread
	f.call(http.MethodGet, api.PathThread+"?repo=id-proj&num=3&admin=1", nil, &eve)
	if len(eve.Versions) != 2 {
		t.Errorf("eve's versions %+v", eve.Versions)
	}
}

// TestSeriesTooLong checks a patch of a series said to be longer than
// maxPatches is filed as an issue's opening, keeping no place for the rest.
func TestSeriesTooLong(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Bob <bob@example.org>", fmt.Sprintf("[PATCH 1/%d] many", defaults().Limits.Patches+1), "Message-ID: <s1@example.org>\n", patchBody("Huge.")), "proj@forge.example")
	th, code := f.thread(true)
	if code != http.StatusOK || th.Kind != api.Issue || len(th.Versions) != 0 {
		t.Errorf("%d %+v", code, th.Summary)
	}
}

var unsubscribeLine = regexp.MustCompile(`(?m)^List-Unsubscribe: <mailto:([^>]+)>\r$`)

// TestUnsubscribeToken checks each mail has its own address that
// unsubscribes whom it is to, whoever mails it; without its token, only
// whom a request verifiably is from is unsubscribed.
func TestUnsubscribeToken(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a1@example.org>\n", "It crashes.\n"), "proj@forge.example")
	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash", "Message-ID: <b1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Me too.\n"), "proj@forge.example")
	f.flush()
	reply := func(from, id string) {
		t.Helper()
		f.deliver(f.mail(from, "Re: Crash", "Message-ID: <"+id+">\nIn-Reply-To: <a1@example.org>\n", "More.\n"), "proj@forge.example")
	}
	reply("Carol <carol@example.org>", "c1@example.org")
	out := f.flush()
	unsub := map[string]string{}
	for _, s := range out {
		m := unsubscribeLine.FindStringSubmatch(s.raw)
		if m == nil || strings.Count(s.raw, "List-Unsubscribe:") != 1 {
			t.Fatalf("to %s, no List-Unsubscribe of its own:\n%s", s.to, s.raw)
		}
		unsub[s.to] = m[1]
	}
	if len(unsub) != 2 || unsub["alice@example.org"] == unsub["bob@example.org"] || !strings.HasPrefix(unsub["bob@example.org"], "proj+1+unsubscribe+") {
		t.Fatalf("unsubscribe addresses %v", unsub)
	}

	// Forged, without a token: let be.
	f.deliver(f.forged("Alice <alice@example.org>", "unsubscribe", "", ""), "proj+1+unsubscribe@forge.example")
	// With bob's token, from anyone: bob is unsubscribed.
	f.deliver(f.forged("Someone <someone@elsewhere.example>", "unsubscribe", "", ""), unsub["bob@example.org"])
	// A token made up: let be.
	f.deliver(f.forged("Alice <alice@example.org>", "unsubscribe", "", ""), "proj+1+unsubscribe+0123456789abcdef01234567@forge.example")
	reply("Carol <carol@example.org>", "c2@example.org")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org"}) {
		t.Errorf("mailed %v, want alice alone", got)
	}
}

// TestHiddenQuiet checks what comes to a thread hidden is mailed on to no
// one, nor told the hooks; and a sender blocked as a spammer is mailed no
// more.
func TestHiddenQuiet(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.Notify = []Notify{{Mail: "watch@elsewhere.example"}} })
	f.deliver(f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a1@example.org>\n", "It crashes.\n"), "proj@forge.example")
	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash", "Message-ID: <b1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Me too.\n"), "proj@forge.example")
	f.flush()

	// Bob's mail is spam: he is mailed no more.
	th, code := f.thread(true)
	if code != http.StatusOK || len(th.Messages) != 2 {
		t.Fatalf("%d messages %+v", code, th.Messages)
	}
	f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 1, Message: th.Messages[1].ID, Hidden: api.Spam}, nil)
	f.deliver(f.mail("Carol <carol@example.org>", "Re: Crash", "Message-ID: <c1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Here too.\n"), "proj@forge.example")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org", "watch@elsewhere.example"}) {
		t.Errorf("mailed %v", got)
	}

	f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 1, Hidden: api.Unwanted}, nil)
	f.deliver(f.mail("Carol <carol@example.org>", "Re: Crash", "Message-ID: <c2@example.org>\nIn-Reply-To: <a1@example.org>\n", "Still.\n"), "proj@forge.example")
	if out := f.flush(); len(out) != 0 {
		t.Errorf("a hidden thread's reply was mailed: %v", recipients(out))
	}
}

// TestRelayKeepsItsOwn checks a message relayed keeps only the fields of
// who wrote it, when, of what and how: none that would steer replies away
// from the thread.
func TestRelayKeepsItsOwn(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@example.org>", "Crash", "Message-ID: <a1@example.org>\n", "It crashes.\n"), "proj@forge.example")
	f.flush()
	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash", "Message-ID: <b1@example.org>\nIn-Reply-To: <a1@example.org>\n"+
		"Mail-Followup-To: evil@elsewhere.example\nMail-Reply-To: evil@elsewhere.example\nErrors-To: evil@elsewhere.example\n"+
		"Resent-From: evil@elsewhere.example\nX-Whatever: 1\nMIME-Version: 1.0\nContent-Type: text/plain; charset=utf-8\n", "Me too.\n"), "proj@forge.example")
	out := f.flush()
	if len(out) != 1 {
		t.Fatalf("sent %+v", out)
	}
	for _, gone := range []string{"evil@", "X-Whatever"} {
		if strings.Contains(out[0].raw, gone) {
			t.Errorf("the relay has %q:\n%s", gone, out[0].raw)
		}
	}
	for _, kept := range []string{"Subject: Re: Crash", "In-Reply-To: <a1@example.org>", "Content-Type: text/plain; charset=utf-8", "Me too."} {
		if !strings.Contains(out[0].raw, kept) {
			t.Errorf("the relay has no %q:\n%s", kept, out[0].raw)
		}
	}
}

// TestHookMergedWhileDue checks an event merged into a hook's job after it
// was read to be run is told, and the job left no trace once run.
func TestHookMergedWhileDue(t *testing.T) {
	var mu sync.Mutex
	var told []HookEvent
	hook := httptest.NewServer(http.HandlerFunc(func(_ http.ResponseWriter, r *http.Request) {
		var ev HookEvent
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		told = append(told, ev)
		mu.Unlock()
	}))
	defer hook.Close()
	f := newFixture(t, func(c *Config) { c.Notify = []Notify{{Webhook: hook.URL, On: []string{api.Commented}}} })
	f.deliver(f.mail("A <a@example.org>", "Issue", "Message-ID: <x@example.org>\n", "x\n"), "proj@forge.example")
	f.deliver(f.mail("B <b@example.org>", "Re: Issue", "Message-ID: <r1@example.org>\nIn-Reply-To: <x@example.org>\n", "y\n"), "proj@forge.example")
	f.flush()

	var read []job
	jobs := func() []job {
		t.Helper()
		var out []job
		err := f.d.store.db.View(func(tx *bolt.Tx) error {
			return tx.Bucket(bucketOutbox).ForEach(func(_, v []byte) error {
				var j job
				if err := json.Unmarshal(v, &j); err != nil {
					return err
				}
				out = append(out, j)
				return nil
			})
		})
		if err != nil {
			t.Fatal(err)
		}
		return out
	}
	read = jobs()
	if len(read) != 1 || read[0].Event == nil {
		t.Fatalf("jobs %+v, want the hook's", read)
	}
	// Merged into it after it was read, as sendDue reads it.
	f.deliver(f.mail("B <b@example.org>", "Re: Issue", "Message-ID: <r2@example.org>\nIn-Reply-To: <x@example.org>\n", "z\n"), "proj@forge.example")
	f.advance(commentWait)
	f.d.run(t.Context(), read[0])
	if len(told) != 1 || told[0].Count != 2 {
		t.Errorf("told %+v, want both comments, merged", told)
	}
	// What is left is the relay of the last comment, due once, and no
	// hook's.
	left := jobs()
	var due int
	if err := f.d.store.db.View(func(tx *bolt.Tx) error {
		due = tx.Bucket(bucketDue).Stats().KeyN
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if slices.ContainsFunc(left, func(j job) bool { return j.Event != nil }) || due != len(left) {
		t.Errorf("%d due, jobs %+v", due, left)
	}
}
