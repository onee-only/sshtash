// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/rsa"
	"crypto/x509"
	"encoding/base64"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-msgauth/dkim"
	"github.com/emersion/go-smtp"
	bolt "go.etcd.io/bbolt"
)

// recorder is an SMTP server of the test's: it keeps the one message it is
// sent, its envelope and its body.
type recorder struct {
	mu   sync.Mutex
	from string
	to   []string
	raw  string
}

type recSession struct {
	r    *recorder
	from string
	to   []string
}

func (s *recSession) Reset()        { s.from, s.to = "", nil }
func (s *recSession) Logout() error { return nil }

func (s *recSession) Mail(from string, _ *smtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *recSession) Rcpt(to string, _ *smtp.RcptOptions) error {
	s.to = append(s.to, to)
	return nil
}

func (s *recSession) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}
	s.r.mu.Lock()
	defer s.r.mu.Unlock()
	s.r.from, s.r.to, s.r.raw = s.from, s.to, string(raw)
	return nil
}

// smtpServer stands up a recording SMTP server on 127.0.0.1:0 and returns
// its address and its recorder.
func smtpServer(t *testing.T) (string, *recorder) {
	t.Helper()
	rec := &recorder{}
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	s := smtp.NewServer(smtp.BackendFunc(func(*smtp.Conn) (smtp.Session, error) {
		return &recSession{r: rec}, nil
	}))
	s.Domain = "smtp.example"
	go func() { _ = s.Serve(l) }()
	t.Cleanup(func() { _ = s.Close() })
	return l.Addr().String(), rec
}

// TestSmarthost checks a mail is dialed to the server [send] names, and
// sent there with its envelope and body whole.
func TestSmarthost(t *testing.T) {
	addr, rec := smtpServer(t)
	f := newFixture(t, func(c *Config) { c.Send = &Send{Addr: addr, TLS: "none"} })
	// Over the real path, not the fixture's recording send.
	f.d.send = f.d.smarthost

	raw := []byte("From: notice@forge.example\r\nSubject: Hi\r\n\r\nhello\r\n")
	if err := f.d.send(f.t.Context(), "bounces+t@forge.example", "to@example.org", raw); err != nil {
		t.Fatal(err)
	}
	rec.mu.Lock()
	defer rec.mu.Unlock()
	if rec.from != "bounces+t@forge.example" {
		t.Errorf("from %q", rec.from)
	}
	if len(rec.to) != 1 || rec.to[0] != "to@example.org" {
		t.Errorf("to %v", rec.to)
	}
	if rec.raw != string(raw) {
		t.Errorf("raw %q", rec.raw)
	}
}

// TestSmarthostDialError checks a send to a server that is not there is an
// error, not a panic.
func TestSmarthostDialError(t *testing.T) {
	f := newFixture(t, func(c *Config) { c.Send = &Send{Addr: "127.0.0.1:1"} })
	if err := f.d.smarthost(f.t.Context(), "a@forge.example", "b@example.org", []byte("x")); err == nil {
		t.Error("a dial to nothing, no error")
	}
}

// TestRunOutbox checks the outbox loop sends a job it is woken to, and
// returns as its context is done.
func TestRunOutbox(t *testing.T) {
	f := newFixture(t, nil)
	done := make(chan struct{})
	got := make(chan sent, 1)
	f.d.send = func(_ context.Context, from, to string, raw []byte) error {
		got <- sent{from: from, to: to, raw: string(raw)}
		return nil
	}

	// A mail job, due now: kept in sent, to one address.
	hash, err := f.d.store.keep("sent", []byte("From: a@forge.example\r\nSubject: Hi\r\n\r\nx\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = f.d.store.db.Update(func(tx *bolt.Tx) error {
		return f.d.enqueue(tx, job{File: hash, To: "to@example.org", Created: f.d.now(), Due: f.d.now()})
	})
	if err != nil {
		t.Fatal(err)
	}

	ctx, cancel := context.WithCancel(f.t.Context())
	go func() { f.d.runOutbox(ctx); close(done) }()
	f.d.wakeOutbox()

	select {
	case m := <-got:
		if m.to != "to@example.org" {
			t.Errorf("sent to %q", m.to)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("the outbox sent nothing")
	}
	cancel()
	select {
	case <-done:
	case <-time.After(5 * time.Second):
		t.Fatal("the outbox did not return")
	}
}

// TestPruneTokens checks a bounce token is forgotten once its mail was
// sent longer ago than tokenKeep, and a newer one kept.
func TestPruneTokens(t *testing.T) {
	f := newFixture(t, nil)
	put := func(token, addr string) {
		err := f.d.store.db.Update(func(tx *bolt.Tx) error {
			return putJSON(tx.Bucket(bucketTokens), []byte(token), tokenRec{Addr: addr, Sent: f.d.now()})
		})
		if err != nil {
			t.Fatal(err)
		}
	}
	has := func(token string) bool {
		got := false
		_ = f.d.store.db.View(func(tx *bolt.Tx) error {
			var tr tokenRec
			var err error
			got, err = getJSON(tx.Bucket(bucketTokens), []byte(token), &tr)
			return err
		})
		return got
	}
	put("old", "old@example.org")
	f.advance(tokenKeep + time.Minute)
	put("new", "new@example.org")
	if err := f.d.pruneTokens(); err != nil {
		t.Fatal(err)
	}
	if has("old") {
		t.Error("an old token kept")
	}
	if !has("new") {
		t.Error("a fresh token forgotten")
	}
}

// TestLoadSigner checks a PEM private key is loaded as a signer, PKCS#8 or
// PKCS#1, and that what is not is an error.
func TestLoadSigner(t *testing.T) {
	dir := t.TempDir()
	write := func(name string, block *pem.Block) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, pem.EncodeToMemory(block), 0o600); err != nil {
			t.Fatal(err)
		}
		return p
	}

	_, ed, _ := ed25519.GenerateKey(rand.Reader)
	p8, err := x509.MarshalPKCS8PrivateKey(ed)
	if err != nil {
		t.Fatal(err)
	}
	rsaKey, err := rsa.GenerateKey(rand.Reader, 2048)
	if err != nil {
		t.Fatal(err)
	}

	for _, c := range []struct {
		name  string
		block *pem.Block
		want  crypto.PublicKey
	}{
		{"pkcs8.pem", &pem.Block{Type: "PRIVATE KEY", Bytes: p8}, ed.Public()},
		{"pkcs1.pem", &pem.Block{Type: "RSA PRIVATE KEY", Bytes: x509.MarshalPKCS1PrivateKey(rsaKey)}, rsaKey.Public()},
	} {
		s, err := loadSigner(write(c.name, c.block))
		if err != nil || s == nil {
			t.Errorf("%s: %v %v", c.name, s, err)
			continue
		}
		if !s.Public().(interface{ Equal(crypto.PublicKey) bool }).Equal(c.want) {
			t.Errorf("%s: not the key loaded", c.name)
		}
	}

	if _, err := loadSigner(filepath.Join(dir, "nope.pem")); err == nil {
		t.Error("a missing file, no error")
	}
	// No PEM in the file at all.
	noPEM := filepath.Join(dir, "nopem.txt")
	if err := os.WriteFile(noPEM, []byte("not pem at all\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadSigner(noPEM); err == nil {
		t.Error("no PEM, no error")
	}
	// A PEM block that is not a key.
	if _, err := loadSigner(write("notkey.pem", &pem.Block{Type: "X", Bytes: []byte("junk")})); err == nil {
		t.Error("not a key, no error")
	}
}

// refuser is an SMTP server of the test's that refuses for good at one
// stage of a mail: "mail", "rcpt" or "data".
type refuser struct{ at string }

func (r refuser) NewSession(*smtp.Conn) (smtp.Session, error) { return refuserSession(r), nil }

type refuserSession refuser

var errRefused = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 1, 1}, Message: "No"}

func (s refuserSession) Reset()        {}
func (s refuserSession) Logout() error { return nil }

func (s refuserSession) Mail(string, *smtp.MailOptions) error {
	if s.at == "mail" {
		return errRefused
	}
	return nil
}

func (s refuserSession) Rcpt(string, *smtp.RcptOptions) error {
	if s.at == "rcpt" {
		return errRefused
	}
	return nil
}

func (s refuserSession) Data(r io.Reader) error {
	_, _ = io.Copy(io.Discard, r)
	if s.at == "data" {
		return errRefused
	}
	return nil
}

// TestRefusedCounts checks a mail the smarthost refuses its recipient, or
// its data, is a bounce of the address, given up on; and one it refuses
// before, its sender, is the server's: tried again, and the address not
// held to it.
func TestRefusedCounts(t *testing.T) {
	for at, bounce := range map[string]bool{"mail": false, "rcpt": true, "data": true} {
		t.Run(at, func(t *testing.T) {
			l, err := net.Listen("tcp", "127.0.0.1:0")
			if err != nil {
				t.Fatal(err)
			}
			srv := smtp.NewServer(refuser{at: at})
			srv.Domain = "smtp.example"
			go func() { _ = srv.Serve(l) }()
			t.Cleanup(func() { _ = srv.Close() })
			f := newFixture(t, func(c *Config) { c.Send = &Send{Addr: l.Addr().String(), TLS: "none"} })
			f.d.send = f.d.smarthost

			err = f.d.send(t.Context(), "bounces+t@forge.example", "to@example.org", []byte("Subject: x\r\n\r\nx\r\n"))
			var ref refused
			if err == nil || errors.As(err, &ref) != bounce {
				t.Fatalf("refused at %s: %v, a bounce %v", at, err, errors.As(err, &ref))
			}

			hash, err := f.d.store.keep("sent", []byte("Subject: x\r\n\r\nx\r\n"))
			if err != nil {
				t.Fatal(err)
			}
			j := job{ID: 1, File: hash, To: "to@example.org", Created: f.d.now(), Due: f.d.now()}
			if err := f.d.store.db.Update(func(tx *bolt.Tx) error { return f.d.enqueue(tx, j) }); err != nil {
				t.Fatal(err)
			}
			f.d.sendDue(t.Context())
			f.d.outbox.jobs.Wait()
			var s senderRec
			var queued int
			err = f.d.store.db.View(func(tx *bolt.Tx) (err error) {
				s, err = getSender(tx, "to@example.org")
				queued = tx.Bucket(bucketOutbox).Stats().KeyN
				return err
			})
			if err != nil {
				t.Fatal(err)
			}
			if (s.Bounces == 1) != bounce || (queued == 0) != bounce {
				t.Errorf("refused at %s: %d bounces, %d jobs queued", at, s.Bounces, queued)
			}
		})
	}
}

// TestSignOversigns checks a field put over one signed, or in where the
// mail had none, breaks the signature, and one not signed does not.
func TestSignOversigns(t *testing.T) {
	f := newFixture(t, nil)
	pub, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	f.d.signer, f.d.conf.Send.DKIM = key, &DKIM{Selector: "s"}
	record := "v=DKIM1; k=ed25519; p=" + base64.StdEncoding.EncodeToString(pub)
	raw := "From: proj <proj+1@forge.example>\r\nReply-To: <proj+1@forge.example>\r\nTo: <alice@example.org>\r\n" +
		"Subject: Re: Crash\r\nDate: Sat, 05 Dec 2026 10:00:00 +0000\r\nMessage-ID: <n1@forge.example>\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: text/plain; charset=utf-8\r\n\r\nIt is fixed.\r\n"
	out, err := f.d.sign([]byte(raw))
	if err != nil {
		t.Fatal(err)
	}
	verifies := func(raw []byte) bool {
		vs, err := dkim.VerifyWithOptions(bytes.NewReader(raw), &dkim.VerifyOptions{
			LookupTXT: func(domain string) ([]string, error) {
				if domain != "s._domainkey.forge.example" {
					return nil, errors.New("no such record")
				}
				return []string{record}, nil
			},
		})
		return err == nil && len(vs) == 1 && vs[0].Err == nil
	}
	if !verifies(out) || !verifies(append([]byte("X-Other: ok\r\n"), out...)) {
		t.Fatal("the signature does not verify, or a field not signed broke it")
	}
	for _, k := range []string{"From", "Sender", "Reply-To", "To", "Cc", "Subject", "Date", "Message-ID", "In-Reply-To", "References", "Content-Type"} {
		if verifies(append([]byte(k+": <mallory@example.net>\r\n"), out...)) {
			t.Errorf("%s put over the mail's: still verifies", k)
		}
	}
}

// TestOutboxSlowJob checks a mail its server is slow to take holds up
// those to elsewhere none, but the next to the same address waits its
// turn.
func TestOutboxSlowJob(t *testing.T) {
	f := newFixture(t, nil)
	release := make(chan struct{})
	sentTo := make(chan string, 3)
	f.d.send = func(ctx context.Context, _, to string, _ []byte) error {
		sentTo <- to
		if to == "slow@example.org" {
			select {
			case <-release:
			case <-ctx.Done():
				return ctx.Err()
			}
		}
		return nil
	}
	hash, err := f.d.store.keep("sent", []byte("From: a@forge.example\r\nSubject: Hi\r\n\r\nx\r\n"))
	if err != nil {
		t.Fatal(err)
	}
	err = f.d.store.db.Update(func(tx *bolt.Tx) error {
		var errs []error
		for _, to := range []string{"slow@example.org", "slow@example.org", "fast@example.org"} {
			errs = append(errs, f.d.enqueue(tx, job{File: hash, To: to, Created: f.d.now(), Due: f.d.now()}))
		}
		return errors.Join(errs...)
	})
	if err != nil {
		t.Fatal(err)
	}

	f.d.sendDue(t.Context())
	got := map[string]int{}
	for range 2 { // the first to slow, and the one to fast, which runs beside it
		select {
		case to := <-sentTo:
			got[to]++
		case <-time.After(5 * time.Second):
			t.Fatalf("sent only %v: a slow mail held up the next", got)
		}
	}
	if got["slow@example.org"] != 1 || got["fast@example.org"] != 1 {
		t.Fatalf("sent %v while the first to slow was sent", got)
	}
	f.d.sendDue(t.Context()) // the second to slow waits for the first
	close(release)
	f.d.outbox.jobs.Wait()
	f.flush()
	if to := <-sentTo; to != "slow@example.org" {
		t.Errorf("then sent to %s", to)
	}
	var queued int
	_ = f.d.store.db.View(func(tx *bolt.Tx) error {
		queued = tx.Bucket(bucketOutbox).Stats().KeyN
		return nil
	})
	if queued != 0 {
		t.Errorf("%d jobs left", queued)
	}
}
