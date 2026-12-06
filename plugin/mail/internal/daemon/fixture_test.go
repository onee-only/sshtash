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
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"slices"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"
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
