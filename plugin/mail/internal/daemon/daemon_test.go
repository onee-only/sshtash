// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/base64"
	"encoding/binary"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"github.com/emersion/go-smtp"
	bolt "go.etcd.io/bbolt"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// dns is a DNS of the test's: TXT records in txt, addresses in ip and mail
// servers in mx, by name; the lookups of a name in temp fail for now, as a
// server failing does (a temperror). It has no reverse records.
type dns struct {
	txt  map[string][]string
	ip   map[string][]string
	mx   map[string][]string
	temp map[string]bool
}

// lookup is what r has of name in records, or the error it gives.
func lookup[T any](r dns, records map[string]T, name string) (T, error) {
	name = strings.TrimSuffix(name, ".")
	var none T
	if r.temp[name] {
		// Bare: DKIM and SPF tell a temporary error by its type.
		return none, &net.DNSError{Err: "server misbehaving", Name: name, IsTemporary: true}
	}
	if v, ok := records[name]; ok {
		return v, nil
	}
	return none, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}

func (r dns) LookupTXT(_ context.Context, name string) ([]string, error) {
	return lookup(r, r.txt, name)
}

func (r dns) LookupMX(_ context.Context, name string) ([]*net.MX, error) {
	hosts, err := lookup(r, r.mx, name)
	mx := make([]*net.MX, len(hosts))
	for i, h := range hosts {
		mx[i] = &net.MX{Host: h + ".", Pref: uint16(10 * (i + 1))}
	}
	return mx, err
}

func (r dns) LookupIPAddr(_ context.Context, name string) ([]net.IPAddr, error) {
	ips, err := lookup(r, r.ip, name)
	addrs := make([]net.IPAddr, len(ips))
	for i, ip := range ips {
		addrs[i] = net.IPAddr{IP: net.ParseIP(ip)}
	}
	return addrs, err
}

func (dns) LookupAddr(_ context.Context, addr string) ([]string, error) {
	return nil, &net.DNSError{Err: "no such host", Name: addr, IsNotFound: true}
}

// sent is a mail the daemon sent.
type sent struct {
	from, to string
	raw      string
}

// fixture is a daemon of the test's: its DNS, its clock, and what it sent.
type fixture struct {
	t    *testing.T
	d    *Daemon
	key  ed25519.PrivateKey // example.org's DKIM key
	now  time.Time
	mu   sync.Mutex
	sent []sent
	fail func(to string) error
}

func newFixture(t *testing.T, edit func(*Config)) *fixture {
	t.Helper()
	conf := defaults()
	conf.Socket = "unix:///unused"
	conf.Data = "unused"
	conf.Domain = "forge.example"
	conf.Admins = []string{"admin@example.org"}
	conf.SMTP.Listen = "127.0.0.1:0"
	conf.Send = &Send{Addr: "smtp.example:587"}
	if edit != nil {
		edit(&conf)
	}
	conf.Data = "unused"
	if err := conf.Validate(); err != nil {
		t.Fatal(err)
	}
	dir, err := os.MkdirTemp("", "mail")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	conf.Data = pluginapi.Path(dir)
	d, err := New(&conf, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f := &fixture{t: t, d: d, key: key, now: time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)}
	d.resolver = dns{txt: map[string][]string{
		"s._domainkey.example.org": {"v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(pub)},
	}}
	d.now = func() time.Time {
		f.mu.Lock()
		defer f.mu.Unlock()
		return f.now
	}
	d.send = func(_ context.Context, from, to string, raw []byte) error {
		f.mu.Lock()
		defer f.mu.Unlock()
		if f.fail != nil {
			if err := f.fail(to); err != nil {
				return err
			}
		}
		f.sent = append(f.sent, sent{from: from, to: to, raw: string(raw)})
		return nil
	}
	f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-secret", Name: "secret"})
	f.accepts("id-proj", api.AcceptsAll)
	return f
}

// accepts has the repository id take a by mail.
func (f *fixture) accepts(id string, a api.Accepts) {
	f.t.Helper()
	var out api.RepoAccepts
	if code := f.call(http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: id, Accepts: a}, &out); code != http.StatusOK || out.Accepts != a {
		f.t.Fatalf("POST accepts: %d %+v", code, out)
	}
}

// advance moves the clock on.
func (f *fixture) advance(d time.Duration) {
	f.mu.Lock()
	f.now = f.now.Add(d)
	f.mu.Unlock()
}

// call asks the daemon as sshtash does, and decodes its answer into out.
func (f *fixture) call(method, path string, in, out any) int {
	f.t.Helper()
	var body io.Reader
	if in != nil {
		raw, err := json.Marshal(in)
		if err != nil {
			f.t.Fatal(err)
		}
		body = bytes.NewReader(raw)
	}
	rec := httptest.NewRecorder()
	f.d.Handler().ServeHTTP(rec, httptest.NewRequest(method, path, body))
	if out != nil && rec.Code == http.StatusOK {
		if err := json.Unmarshal(rec.Body.Bytes(), out); err != nil {
			f.t.Fatalf("%s %s: %v", method, path, err)
		}
	}
	return rec.Code
}

func (f *fixture) repos(repos ...api.Repo) api.Repos {
	var out api.Repos
	if code := f.call(http.MethodPut, api.PathRepos, repos, &out); code != http.StatusOK {
		f.t.Fatalf("PUT repos: %d", code)
	}
	return out
}

// mail is a message from from, signed by example.org if it is of it.
func (f *fixture) mail(from, subject, headers, body string) []byte {
	raw := fmt.Sprintf("From: %s\r\nTo: proj@forge.example\r\nSubject: %s\r\nDate: Mon, 2 Nov 2026 10:00:00 +0000\r\n%s\r\n%s",
		from, subject, strings.ReplaceAll(headers, "\n", "\r\n"), strings.ReplaceAll(body, "\n", "\r\n"))
	if !strings.Contains(from, "@example.org") {
		return []byte(raw)
	}
	var b bytes.Buffer
	err := dkim.Sign(&b, strings.NewReader(raw), &dkim.SignOptions{Domain: "example.org", Selector: "s", Signer: f.key})
	if err != nil {
		f.t.Fatal(err)
	}
	return b.Bytes()
}

// deliver gives the daemon raw, to the addresses to, as LMTP would.
func (f *fixture) deliver(raw []byte, to ...string) {
	f.t.Helper()
	env := envelope{MailFrom: "sender@example.org", Helo: "mx.example.org"}
	for _, addr := range to {
		r, err := f.d.recipient(addr)
		if err != nil {
			f.t.Fatalf("%s: %v", addr, err)
		}
		env.Rcpts = append(env.Rcpts, r)
	}
	if err := f.d.ingest(f.t.Context(), env, raw); err != nil {
		f.t.Fatal(err)
	}
}

// flush sends what is due, letters written and then sent, and returns
// what was sent since the last flush.
func (f *fixture) flush() []sent {
	for range 10 {
		next := f.d.sendDue(f.t.Context())
		f.d.outbox.jobs.Wait()
		if !f.due() && (next.IsZero() || next.After(f.d.now())) {
			break
		}
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	out := f.sent
	f.sent = nil
	return out
}

// due reports whether a job is due now.
func (f *fixture) due() bool {
	now, due := f.d.now(), false
	_ = f.d.store.db.View(func(tx *bolt.Tx) error {
		if k, _ := tx.Bucket(bucketDue).Cursor().First(); k != nil {
			due = !time.Unix(0, int64(binary.BigEndian.Uint64(k))).After(now) //nolint:gosec // written from a time
		}
		return nil
	})
	return due
}

func (f *fixture) thread(admin bool) (api.Thread, int) {
	var t api.Thread
	q := url.Values{"repo": {"id-proj"}, "num": {"1"}}
	if admin {
		q.Set("admin", "1")
	}
	code := f.call(http.MethodGet, api.PathThread+"?"+q.Encode(), nil, &t)
	return t, code
}

// list is the repository id-proj's threads of kind, every one the viewer
// may see: the admin, those hidden too.
func (f *fixture) list(kind api.Kind, admin bool) []api.Summary {
	q := url.Values{"kind": {string(kind)}}
	if admin {
		q.Set("admin", "1")
		q.Set("hidden", "1")
	}
	return f.page(q).Items
}

// page is the threads of the repository id-proj asked for with q.
func (f *fixture) page(q url.Values) api.Threads {
	f.t.Helper()
	var out api.Threads
	q.Set("repo", "id-proj")
	if code := f.call(http.MethodGet, api.PathThreads+"?"+q.Encode(), nil, &out); code != http.StatusOK {
		f.t.Fatalf("GET threads?%s: %d", q.Encode(), code)
	}
	return out
}

func recipients(s []sent) []string {
	var out []string
	for _, m := range s {
		out = append(out, m.to)
	}
	slices.Sort(out)
	return out
}

// TestIssueThread checks an issue is opened and numbered, its sender told
// its number, replies to it filed in it and mailed to those who wrote,
// and an unverified reply kept and shown but mailed on to no one.
func TestIssueThread(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@example.org>", "Crash on an empty repository", "Message-ID: <a1@example.org>\n", "It crashes.\n"), "proj@forge.example")
	out := f.flush()
	if len(out) != 1 || out[0].to != "alice@example.org" || !strings.Contains(out[0].raw, "#1 of proj") {
		t.Fatalf("sent %+v", out)
	}
	if !strings.HasPrefix(out[0].from, "bounces+") || !strings.Contains(out[0].raw, "In-Reply-To: <a1@example.org>") {
		t.Errorf("the notice: from %s\n%s", out[0].from, out[0].raw)
	}

	f.deliver(f.mail("Bob <bob@example.org>", "Re: Crash on an empty repository", "Message-ID: <b1@example.org>\nIn-Reply-To: <a1@example.org>\n", "Me too.\n"), "proj@forge.example")
	out = f.flush()
	if got := recipients(out); !slices.Equal(got, []string{"alice@example.org"}) {
		t.Fatalf("bob's reply went to %v", got)
	}
	relay := out[0].raw
	for _, want := range []string{"From: \"Bob via proj\" <proj+1@forge.example>", "Reply-To: <proj+1@forge.example>",
		"List-Id: <proj.forge.example>", "Message-ID: <b1@example.org>", "Me too."} {
		if !strings.Contains(relay, want) {
			t.Errorf("the relay has no %q:\n%s", want, relay)
		}
	}
	if strings.Contains(relay, "DKIM-Signature") || strings.Contains(relay, "Received:") {
		t.Errorf("the relay kept how it came:\n%s", relay)
	}

	// Unverified: no DKIM, and SPF not asked (LMTP).
	f.deliver(f.mail("Carol <carol@elsewhere.example>", "Re: Crash", "Message-ID: <c1@elsewhere.example>\nReferences: <a1@example.org> <b1@example.org>\n", "Spam?\n"), "proj@forge.example")
	if out := f.flush(); len(out) != 0 {
		t.Errorf("an unverified reply was mailed on: %+v", out)
	}
	// To the thread's address, with no reference to it.
	f.deliver(f.mail("Bob <bob@example.org>", "about #1", "Message-ID: <b2@example.org>\n", "By address.\n"), "proj+1@forge.example")
	if got := recipients(f.flush()); !slices.Equal(got, []string{"alice@example.org"}) {
		t.Errorf("by address, mailed to %v", got)
	}

	th, code := f.thread(false)
	if code != http.StatusOK || th.Kind != api.Issue || th.Title != "Crash on an empty repository" || th.Comments != 3 || th.Address != "proj+1@forge.example" {
		t.Fatalf("%d %+v", code, th.Summary)
	}
	if len(th.Messages) != 4 || th.Messages[0].Kind != api.Opening || th.Messages[2].Verified || th.Messages[2].Text != "Spam?\n" {
		t.Errorf("messages %+v", th.Messages)
	}
	if th.Unread {
		t.Error("unread, to anyone but the admin")
	}

	// The next thread is #2, and a delivery again is the same message.
	f.deliver(f.mail("Dan <dan@example.org>", "Feature request", "Message-ID: <d1@example.org>\n", "Please.\n"), "proj@forge.example")
	f.deliver(f.mail("Dan <dan@example.org>", "Feature request", "Message-ID: <d1@example.org>\n", "Please.\n"), "proj@forge.example")
	if l := f.list(api.Issue, true); len(l) != 2 || l[0].Num != 2 || !l[0].Unread {
		t.Errorf("issues %+v", l)
	}
	repos := f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true})
	if c := repos.Counts["id-proj"]; c.Issues != 2 || c.Unread != 2 {
		t.Errorf("counts %+v", c)
	}
}

const diff = `diff --git a/a.txt b/a.txt
index 1111111..2222222 100644
--- a/a.txt
+++ b/a.txt
@@ -1 +1 @@
-one
+two
`

func patchBody(msg string) string { return msg + "\n---\n a.txt | 2 +-\n\n" + diff }

// TestSeries checks a series is one patch thread, its versions in it
// whether they are sent as replies or not, and the hooks told of it once
// it has all come.
func TestSeries(t *testing.T) {
	var mu sync.Mutex
	var hooked []HookEvent
	hook := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var ev HookEvent
		_ = json.NewDecoder(r.Body).Decode(&ev)
		mu.Lock()
		hooked = append(hooked, ev)
		mu.Unlock()
	}))
	defer hook.Close()
	f := newFixture(t, func(c *Config) { c.Notify = []Notify{{Webhook: hook.URL, Kinds: []string{"patch"}}} })
	bob := "Bob <bob@example.org>"
	f.deliver(f.mail(bob, "[PATCH 0/2] Two things", "Message-ID: <s0@example.org>\n", "A cover.\n\nbase-commit: 0123456789abcdef0123456789abcdef01234567\n"), "proj@forge.example")
	f.deliver(f.mail(bob, "[PATCH 1/2] one", "Message-ID: <s1@example.org>\nIn-Reply-To: <s0@example.org>\n", patchBody("First.")), "proj@forge.example")
	f.flush()
	if len(hooked) != 0 {
		t.Fatalf("hooked %+v before the series came", hooked)
	}
	f.deliver(f.mail(bob, "[PATCH 2/2] two", "Message-ID: <s2@example.org>\nIn-Reply-To: <s0@example.org>\n", patchBody("Second.")), "proj@forge.example")
	f.flush()
	if len(hooked) != 1 || hooked[0].Event != api.Opened || hooked[0].Count != 3 || hooked[0].Patches != 2 {
		t.Fatalf("hooked %+v", hooked)
	}

	th, code := f.thread(true)
	if code != http.StatusOK || th.Kind != api.Patch || th.Title != "Two things" || len(th.Versions) != 1 {
		t.Fatalf("%d %+v", code, th.Summary)
	}
	if v := th.Versions[0]; v.Total != 2 || v.Have != 2 || v.Base != "0123456789abcdef0123456789abcdef01234567" {
		t.Errorf("version %+v", v)
	}
	var s api.Series
	f.call(http.MethodGet, api.PathVersion+"?repo=id-proj&num=1&version=1", nil, &s)
	if len(s.Patches) != 2 || s.Patches[1].Title != "two" || s.Patches[1].Message != "two\n\nSecond." || !strings.HasPrefix(s.Patches[0].Diff, "diff --git") {
		t.Errorf("series %+v", s)
	}

	// v2 in reply to v1, v3 not: both are #1's.
	f.deliver(f.mail(bob, "[PATCH v2] Two things", "Message-ID: <v2@example.org>\nIn-Reply-To: <s0@example.org>\n", patchBody("Both.")), "proj@forge.example")
	f.deliver(f.mail(bob, "[PATCH v3] Two things", "Message-ID: <v3@example.org>\n", patchBody("Both, again.")), "proj@forge.example")
	th, code = f.thread(true)
	if code != http.StatusOK || len(th.Versions) != 3 || th.Patches != 1 {
		t.Errorf("%d versions %+v", code, th.Versions)
	}
	if l := f.list(api.Patch, false); len(l) != 1 {
		t.Errorf("patches %+v", l)
	}
	f.flush()
	if len(hooked) != 3 || hooked[2].Event != api.Revised || hooked[2].Version != 3 {
		t.Errorf("hooked %+v", hooked)
	}
}

// TestComments checks comments are told the hooks of merged, a while
// after the first.
func TestComments(t *testing.T) {
	dir := t.TempDir()
	out := filepath.Join(dir, "events")
	f := newFixture(t, func(c *Config) {
		c.Notify = []Notify{{Exec: []string{"/bin/sh", "-c", "cat >> " + out + "; echo >> " + out}, On: []string{api.Commented}}}
	})
	f.deliver(f.mail("A <a@example.org>", "Issue", "Message-ID: <x@example.org>\n", "x\n"), "proj@forge.example")
	for i := range 3 {
		f.deliver(f.mail("B <b@example.org>", "Re: Issue", fmt.Sprintf("Message-ID: <r%d@example.org>\nIn-Reply-To: <x@example.org>\n", i), "y\n"), "proj@forge.example")
	}
	f.flush()
	if _, err := os.Stat(out); err == nil {
		t.Fatal("told before commentWait")
	}
	f.advance(commentWait)
	f.flush()
	raw, err := os.ReadFile(out)
	if err != nil {
		t.Fatal(err)
	}
	lines := strings.Split(strings.TrimSpace(string(raw)), "\n")
	var ev HookEvent
	if len(lines) != 1 || json.Unmarshal([]byte(lines[0]), &ev) != nil || ev.Count != 3 || ev.Num != 1 || ev.Event != api.Commented {
		t.Errorf("told %q", raw)
	}
}

// TestRecipients checks the addresses mail is taken at.
func TestRecipients(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("A <a@example.org>", "One", "", "x\n"), "proj@forge.example")
	for addr, want := range map[string]error{
		"proj@forge.example":               nil,
		"PROJ@Forge.Example":               nil,
		"proj+1@forge.example":             nil,
		"proj+1+unsubscribe@forge.example": nil,
		"proj+2@forge.example":             errNoNum,
		"proj+x@forge.example":             errNoRepo,
		"secret@forge.example":             errNoRepo, // private
		"nope@forge.example":               errNoRepo,
		"proj@elsewhere.example":           errNoRelay,
	} {
		r, err := f.d.recipient(addr)
		if !errors.Is(err, want) && (err != nil || want != nil) {
			t.Errorf("%s: %v, want %v", addr, err, want)
		}
		if err == nil && r.Repo != "id-proj" {
			t.Errorf("%s: %+v", addr, r)
		}
	}

	// A repository named bounces is mailed as any other; a bounce is to
	// a token sendMail makes.
	f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-b", Name: "bounces", Public: true})
	f.accepts("id-b", api.AcceptsAll)
	f.deliver(f.mail("A <a@example.org>", "One", "", "x\n"), "bounces@forge.example")
	for addr, want := range map[string]rcpt{
		"bounces@forge.example":                          {Repo: "id-b", Name: "bounces"},
		"bounces+1@forge.example":                        {Repo: "id-b", Name: "bounces", Num: 1},
		"bounces+0123456789ABCDEF01234567@forge.example": {Bounce: "0123456789abcdef01234567"},
	} {
		r, err := f.d.recipient(addr)
		want.Addr = addr
		if err != nil || r != want {
			t.Errorf("%s: %+v, %v; want %+v", addr, r, err, want)
		}
	}
}

// refused gives the daemon raw, to the addresses to, as deliver does, and
// is the SMTP error it refuses it with: nil if it takes it.
func (f *fixture) refused(raw []byte, to ...string) *smtp.SMTPError {
	f.t.Helper()
	env := envelope{MailFrom: "sender@example.org", Helo: "mx.example.org"}
	for _, addr := range to {
		r, err := f.d.recipient(addr)
		if err != nil {
			f.t.Fatalf("%s: %v", addr, err)
		}
		env.Rcpts = append(env.Rcpts, r)
	}
	err := f.d.ingest(f.t.Context(), env, raw)
	var se *smtp.SMTPError
	if err != nil && !errors.As(err, &se) {
		f.t.Fatal(err)
	}
	return se
}

// kept is how many messages the daemon has kept.
func (f *fixture) kept() int {
	n := 0
	_ = filepath.WalkDir(filepath.Join(string(f.d.conf.Data), "raw"), func(_ string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// TestAccepts checks a repository takes nothing new until it is said to,
// issues alone or patches too, refusing the rest as it is sent and keeping
// none of it; that replies to its threads, new versions of its series and
// the admin's mail it takes whatever it takes; and that what it takes is
// read and set, and listed with the repositories.
func TestAccepts(t *testing.T) {
	f := newFixture(t, nil)
	var got api.RepoAccepts
	f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-new", Name: "new", Public: true})
	if code := f.call(http.MethodGet, api.PathAccepts+"?repo=id-new", nil, &got); code != http.StatusOK || got.Accepts != api.AcceptsNone {
		t.Errorf("a new repository: %d %+v", code, got)
	}
	if out := f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-new", Name: "new", Public: true}); out.Accepts["id-proj"] != api.AcceptsAll || out.Accepts["id-new"] != api.AcceptsNone {
		t.Errorf("listed %+v", out.Accepts)
	}
	for _, c := range []struct {
		method, path string
		in           any
		want         int
	}{
		{http.MethodGet, api.PathAccepts + "?repo=nope", nil, http.StatusNotFound},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "nope", Accepts: api.AcceptsAll}, http.StatusNotFound},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "id-proj", Accepts: "some"}, http.StatusBadRequest},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "id-proj"}, http.StatusBadRequest},
	} {
		if code := f.call(c.method, c.path, c.in, nil); code != c.want {
			t.Errorf("%s %s %+v: %d, want %d", c.method, c.path, c.in, code, c.want)
		}
	}

	// An issue and a series, while proj takes all.
	bob := "Bob <bob@example.org>"
	f.deliver(f.mail("A <a@example.org>", "One", "Message-ID: <o@example.org>\n", "x\n"), "proj@forge.example")
	f.deliver(f.mail(bob, "[PATCH] one", "Message-ID: <p1@example.org>\n", patchBody("First.")), "proj@forge.example")

	f.accepts("id-proj", api.AcceptsNone)
	kept := f.kept()
	for what, raw := range map[string][]byte{
		"an issue":           f.mail("C <c@example.org>", "Two", "Message-ID: <c1@example.org>\n", "y\n"),
		"a patch":            f.mail(bob, "[PATCH] other", "Message-ID: <p9@example.org>\n", patchBody("Other.")),
		"a reply to nothing": f.mail("C <c@example.org>", "Re: Gone", "Message-ID: <c2@example.org>\nIn-Reply-To: <none@example.org>\n", "y\n"),
	} {
		if se := f.refused(raw, "proj@forge.example"); se == nil || se.Code != 550 || !strings.Contains(se.Message, "proj takes no new issues or patches") {
			t.Errorf("%s, taking nothing: %v", what, se)
		}
	}
	if f.kept() != kept {
		t.Errorf("kept %d messages refused", f.kept()-kept)
	}
	for what, c := range map[string]struct {
		raw []byte
		to  string
	}{
		"a reply":            {f.mail("C <c@example.org>", "Re: One", "Message-ID: <c3@example.org>\nIn-Reply-To: <o@example.org>\n", "y\n"), "proj@forge.example"},
		"a reply to its own": {f.mail("C <c@example.org>", "Re: One", "Message-ID: <c4@example.org>\n", "y\n"), "proj+1@forge.example"},
		"a new version":      {f.mail(bob, "[PATCH v2] one", "Message-ID: <p2@example.org>\n", patchBody("First, again.")), "proj@forge.example"},
		"the admin's":        {f.mail("Admin <admin@example.org>", "Three", "Message-ID: <ad@example.org>\n", "z\n"), "proj@forge.example"},
		"an unsubscribe":     {f.mail("C <c@example.org>", "unsubscribe", "", ""), "proj+1+unsubscribe@forge.example"},
	} {
		if se := f.refused(c.raw, c.to); se != nil {
			t.Errorf("%s, taking nothing: %v", what, se)
		}
	}
	if l := f.list(api.Patch, true); len(l) != 1 || l[0].Versions != 2 {
		t.Errorf("patches %+v", l)
	}
	if l := f.list(api.Issue, true); len(l) != 2 || l[0].Title != "Three" || l[1].Comments != 2 {
		t.Errorf("issues %+v", l)
	}

	f.accepts("id-proj", api.AcceptsIssues)
	if se := f.refused(f.mail("C <c@example.org>", "Four", "Message-ID: <c5@example.org>\n", "y\n"), "proj@forge.example"); se != nil {
		t.Errorf("an issue, taking issues: %v", se)
	}
	if se := f.refused(f.mail(bob, "[PATCH] other", "Message-ID: <p8@example.org>\n", patchBody("Other.")), "proj@forge.example"); se == nil || !strings.Contains(se.Message, "proj takes issues by mail, not patches") {
		t.Errorf("a patch, taking issues: %v", se)
	}
	if se := f.refused(f.mail(bob, "[PATCH v3] one", "Message-ID: <p3@example.org>\nIn-Reply-To: <p2@example.org>\n", patchBody("First, at last.")), "proj@forge.example"); se != nil {
		t.Errorf("a new version, taking issues: %v", se)
	}

	// To two repositories, one taking it: taken there alone.
	f.accepts("id-new", api.AcceptsAll)
	if se := f.refused(f.mail(bob, "[PATCH] both", "Message-ID: <p7@example.org>\n", patchBody("Both.")), "proj@forge.example", "new@forge.example"); se != nil {
		t.Errorf("to both: %v", se)
	}
	var in api.Threads
	f.call(http.MethodGet, api.PathThreads+"?repo=id-new&kind=patch", nil, &in)
	if len(in.Items) != 1 || len(f.list(api.Patch, true)) != 1 {
		t.Errorf("new has %+v, proj %+v", in, f.list(api.Patch, true))
	}
}

// TestHide checks what is hidden is hidden from anyone but the admin, and
// spam hides what its sender mails from then on.
func TestHide(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("S <spammer@example.org>", "Buy", "Message-ID: <s@example.org>\n", "now\n"), "proj@forge.example")
	if code := f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 1, Hidden: api.Spam}, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	if _, code := f.thread(false); code != http.StatusNotFound {
		t.Errorf("a hidden thread, to anyone: %d", code)
	}
	if th, code := f.thread(true); code != http.StatusOK || th.Hidden != api.Spam {
		t.Errorf("to the admin: %d %+v", code, th.Summary)
	}
	f.flush()
	f.deliver(f.mail("S <spammer@example.org>", "Buy more", "Message-ID: <s2@example.org>\n", "now\n"), "proj@forge.example")
	if out := f.flush(); len(out) != 0 {
		t.Errorf("spam was answered: %+v", out)
	}
	if l := f.list(api.Issue, false); len(l) != 0 {
		t.Errorf("listed %+v", l)
	}
	if l := f.list(api.Issue, true); len(l) != 2 || l[0].Hidden != api.Spam {
		t.Errorf("to the admin %+v", l)
	}
	// Shown again, the sender is not blocked any more.
	f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 2}, nil)
	f.deliver(f.mail("S <spammer@example.org>", "Sorry", "Message-ID: <s3@example.org>\n", "really\n"), "proj@forge.example")
	if l := f.list(api.Issue, false); len(l) != 2 {
		t.Errorf("after unblocking %+v", l)
	}

	// A message not verified, marked spam, blocks not whom it says it is
	// from: anyone may say so.
	f.deliver([]byte("From: Alice <alice@example.org>\r\nSubject: Forged\r\nMessage-ID: <f@x>\r\n\r\nspam\r\n"), "proj@forge.example")
	issues := f.list(api.Issue, true)
	if len(issues) != 4 || issues[0].Title != "Forged" {
		t.Fatalf("to the admin %+v", issues)
	}
	num := issues[0].Num
	if code := f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: num, Hidden: api.Spam}, nil); code != http.StatusOK {
		t.Fatal(code)
	}
	f.deliver(f.mail("Alice <alice@example.org>", "Real", "Message-ID: <real@example.org>\n", "hi\n"), "proj@forge.example")
	if l := f.list(api.Issue, false); len(l) != 3 || l[0].Title != "Real" {
		t.Errorf("Alice blocked by a forgery: %+v", l)
	}
}

// TestThreadPages checks a list is of the state asked for, its hidden
// threads the admin's alone to ask for, and paged: so many at most,
// below a number, and saying whether there are more.
func TestThreadPages(t *testing.T) {
	f := newFixture(t, nil)
	for i := 1; i <= 5; i++ {
		n := strconv.Itoa(i)
		f.deliver(f.mail("A <a@example.org>", "Issue "+n, "Message-ID: <"+n+"@example.org>\n", "x\n"), "proj@forge.example")
	}
	f.call(http.MethodPost, api.PathState, api.StateRequest{Repo: "id-proj", Num: 2, State: api.Closed}, nil)
	f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 4, Hidden: api.Spam}, nil)
	nums := func(p api.Threads) string {
		var out []string
		for _, s := range p.Items {
			out = append(out, strconv.Itoa(s.Num))
		}
		return fmt.Sprintf("%s more=%v", strings.Join(out, " "), p.More)
	}
	for _, c := range []struct {
		q    string
		want string
	}{
		{"", "5 3 2 1 more=false"},
		{"limit=2", "5 3 more=true"},
		{"limit=2&before=3", "2 1 more=false"},
		{"limit=1&before=2", "1 more=false"},
		{"before=9", "5 3 2 1 more=false"},
		{"limit=4", "5 3 2 1 more=false"},
		{"state=open", "5 3 1 more=false"},
		{"state=closed", "2 more=false"},
		{"state=open&limit=2", "5 3 more=true"},
		{"hidden=1", "5 3 2 1 more=false"},
		{"admin=1", "5 3 2 1 more=false"},
		{"admin=1&hidden=1&limit=2", "5 4 more=true"},
		{"admin=1&hidden=1&state=open&before=5", "4 3 1 more=false"},
	} {
		q, err := url.ParseQuery(c.q)
		if err != nil {
			t.Fatal(err)
		}
		q.Set("kind", string(api.Issue))
		if got := nums(f.page(q)); got != c.want {
			t.Errorf("%s: %s, want %s", c.q, got, c.want)
		}
	}
}

// TestState checks the admin closing a thread tells its subscribers, and
// its counts.
func TestState(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("A <a@example.org>", "One", "Message-ID: <o@example.org>\n", "x\n"), "proj@forge.example")
	f.flush()
	var s api.Summary
	if code := f.call(http.MethodPost, api.PathState, api.StateRequest{Repo: "id-proj", Num: 1, State: api.Closed}, &s); code != http.StatusOK || s.State != api.Closed {
		t.Fatalf("%d %+v", code, s)
	}
	out := f.flush()
	if len(out) != 1 || out[0].to != "a@example.org" || !strings.Contains(out[0].raw, "#1 was closed.") {
		t.Errorf("sent %+v", out)
	}
	f.call(http.MethodPost, api.PathRead, api.ReadRequest{Repo: "id-proj", Num: 1}, nil)
	if c := f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}).Counts["id-proj"]; c != (api.Counts{}) {
		t.Errorf("counts %+v", c)
	}
	if code := f.call(http.MethodPost, api.PathState, api.StateRequest{Repo: "id-proj", Num: 9, State: api.Closed}, nil); code != http.StatusNotFound {
		t.Errorf("no such thread: %d", code)
	}
}

// TestBounces checks an address mail to which bounces, or is refused, is
// mailed no more, and one that unsubscribes is not.
func TestBounces(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("A <a@example.org>", "One", "Message-ID: <o@example.org>\n", "x\n"), "proj@forge.example")
	out := f.flush() // a@'s notice
	if len(out) != 1 || !strings.HasPrefix(out[0].from, "bounces+") {
		t.Fatalf("sent %+v", out)
	}
	token := strings.TrimSuffix(strings.TrimPrefix(out[0].from, "bounces+"), "@forge.example")
	f.deliver([]byte("From: MAILER-DAEMON@example.org\r\nSubject: Undelivered\r\nAuto-Submitted: auto-replied\r\n\r\ngone\r\n"), "bounces+"+token+"@forge.example")
	f.fail = func(string) error { return refused{&smtp.SMTPError{Code: 550, Message: "no such user"}} }
	for i := range 3 {
		f.deliver(f.mail("B <b@example.org>", "Re: One", fmt.Sprintf("Message-ID: <r%d@example.org>\nIn-Reply-To: <o@example.org>\n", i), "y\n"), "proj@forge.example")
		f.flush()
	}
	f.fail = nil
	f.deliver(f.mail("B <b@example.org>", "Re: One", "Message-ID: <r9@example.org>\nIn-Reply-To: <o@example.org>\n", "y\n"), "proj@forge.example")
	if out := f.flush(); len(out) != 0 {
		t.Errorf("mailed an address that bounced: %+v", out)
	}

	// b@ unsubscribes from #1.
	f.deliver(f.mail("C <c@example.org>", "Re: One", "Message-ID: <c1@example.org>\nIn-Reply-To: <o@example.org>\n", "z\n"), "proj@forge.example")
	f.flush()
	f.deliver(f.mail("B <b@example.org>", "unsubscribe", "", ""), "proj+1+unsubscribe@forge.example")
	f.deliver(f.mail("C <c@example.org>", "Re: One", "Message-ID: <c2@example.org>\nIn-Reply-To: <o@example.org>\n", "z\n"), "proj@forge.example")
	if got := recipients(f.flush()); len(got) != 0 {
		t.Errorf("mailed %v", got)
	}
}

// TestSMTP checks mail comes over SMTP, and what is refused is refused in
// the session: an address, or a message its repository does not take.
func TestSMTP(t *testing.T) {
	f := newFixture(t, nil)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := f.d.newSMTP(false)
	go func() { _ = s.Serve(limit(l, 2, 4)) }()
	defer func() { _ = s.Close() }()

	c, err := smtp.Dial(l.Addr().String())
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = c.Close() }()
	if err := c.Mail("x@elsewhere.example", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("nope@forge.example", nil); err == nil || !strings.Contains(err.Error(), "No such repository") {
		t.Errorf("rcpt nope: %v", err)
	}
	if err := c.Rcpt("proj@forge.example", nil); err != nil {
		t.Fatal(err)
	}
	w, err := c.Data()
	if err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("From: x@elsewhere.example\r\nSubject: Over SMTP\r\n\r\nhello\r\n")); err != nil {
		t.Fatal(err)
	}
	if err := w.Close(); err != nil {
		t.Fatal(err)
	}
	th, code := f.thread(false)
	if code != http.StatusOK || th.Title != "Over SMTP" || th.Verified || len(th.Messages) != 1 {
		t.Fatalf("%d %+v", code, th)
	}
	raw, err := f.d.store.read("raw", th.Messages[0].ID)
	if err != nil {
		t.Fatal(err)
	}
	if !strings.HasPrefix(string(raw), "Received: from ") || !strings.Contains(string(raw), "spf=none") {
		t.Errorf("kept as\n%s", raw)
	}

	// Taking nothing new, proj refuses it after the data.
	f.accepts("id-proj", api.AcceptsNone)
	if err := c.Mail("x@elsewhere.example", nil); err != nil {
		t.Fatal(err)
	}
	if err := c.Rcpt("proj@forge.example", nil); err != nil {
		t.Fatal(err)
	}
	if w, err = c.Data(); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("From: x@elsewhere.example\r\nSubject: Another\r\n\r\nhello\r\n")); err != nil {
		t.Fatal(err)
	}
	var se *smtp.SMTPError
	if err := w.Close(); !errors.As(err, &se) || se.Code != 550 || !strings.Contains(se.Message, "proj takes no new issues") {
		t.Errorf("refused with %v", err)
	}
}

// TestOldStore checks a store kept before its indexes were is indexed as
// it is opened: its repositories found by name, its threads listed, and
// its outbox sent.
func TestOldStore(t *testing.T) {
	f := newFixture(t, nil)
	f.deliver(f.mail("Alice <alice@example.org>", "One", "Message-ID: <a@example.org>\n", "x\n"), "proj@forge.example")
	err := f.d.store.db.Update(func(tx *bolt.Tx) error {
		return errors.Join(tx.DeleteBucket(bucketNames), tx.DeleteBucket(bucketDue), tx.DeleteBucket(bucketHookKeys),
			tx.DeleteBucket(bucketSummary))
	})
	if err != nil {
		t.Fatal(err)
	}
	old := f.d
	if err := old.Close(); err != nil {
		t.Fatal(err)
	}
	d, err := New(old.conf, old.log)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	d.resolver, d.now, d.send = old.resolver, old.now, old.send
	f.d = d

	if r, err := d.recipient("Proj+1@forge.example"); err != nil || r.Repo != "id-proj" {
		t.Errorf("by name: %+v %v", r, err)
	}
	if l := f.list("", false); len(l) != 1 || l[0].Title != "One" {
		t.Errorf("listed %+v", l)
	}
	if out := f.flush(); len(out) != 1 || out[0].to != "alice@example.org" {
		t.Errorf("sent %+v", out)
	}
}

// TestExample checks the example configuration is one.
func TestExample(t *testing.T) {
	c, err := Load(filepath.Join("..", "..", "sshtash-mail.example.toml"))
	if err != nil {
		t.Fatal(err)
	}
	if c.Domain != "forge.example" || c.SMTP.Listen != ":25" || c.Send != nil || c.Limits != defaults().Limits {
		t.Errorf("%+v", c)
	}
}

func TestConfig(t *testing.T) {
	dir := t.TempDir()
	write := func(body string) string {
		p := filepath.Join(dir, "mail.toml")
		if err := os.WriteFile(p, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	base := "socket = \"unix:///tmp/m.sock\"\ndata = \"data\"\ndomain = \"Forge.Example.\"\nadmins = [\"Me@Example.org\"]\n[smtp]\nlmtp = \"127.0.0.1:2525\"\n"
	c, err := Load(write(base))
	if err != nil {
		t.Fatal(err)
	}
	if c.Domain != "forge.example" || string(c.Data) != filepath.Join(dir, "data") || !c.isAdmin("me@example.org") {
		t.Errorf("%+v", c)
	}
	// What a file leaves out of [limits] keeps its default.
	c, err = Load(write(base + "[limits]\nthread_messages = 50\nbounces = 1\n"))
	if err != nil {
		t.Fatal(err)
	}
	want := defaults().Limits
	want.ThreadMessages, want.Bounces = 50, 1
	if c.Limits != want {
		t.Errorf("limits = %+v, want %+v", c.Limits, want)
	}
	for body, want := range map[string]string{
		base + "unknown = 1\n":                              "unknown",
		strings.Replace(base, "admins", "x", 1):             "x",
		base + "[[notify]]\nmail = \"a@b\"\n":               "needs [send]",
		base + "[[notify]]\nwebhook = \"ftp://x\"\n":        "not an http(s) URL",
		base + "[[notify]]\nexec = [\"x\"]\non = [\"y\"]\n": "on \"y\"",
		base + "[limits]\nthread_messages = 0\n":            "limits.thread_messages 0",
		base + "[limits]\nreading = -1\n":                   "limits.reading -1",
		base + "[limits]\noutbox_workers = 0\n":             "limits.outbox_workers 0",
		base + "[limits]\nthreads = 1\n":                    "threads",
	} {
		if _, err := Load(write(body)); err == nil || !strings.Contains(err.Error(), want) {
			t.Errorf("%q: %v, want %q", body, err, want)
		}
	}
	// Whoever reaches an http socket is the admin: on loopback alone.
	for sock, ok := range map[string]bool{
		"http://127.0.0.1:8025": true, "http://[::1]:8025": true, "http://localhost:8025": true, "http://127.8.9.1:8025": true,
		"http://0.0.0.0:8025": false, "http://:8025": false, "http://[::]:8025": false, "http://192.0.2.1:8025": false,
		"http://mail.example:8025": false,
	} {
		_, err := Load(write(strings.Replace(base, "unix:///tmp/m.sock", sock, 1)))
		if (err == nil) != ok {
			t.Errorf("socket %s: %v", sock, err)
		}
	}
}
