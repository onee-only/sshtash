// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/hmac"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"io"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-message/mail"
	"github.com/emersion/go-message/textproto"
	"github.com/emersion/go-msgauth/dkim"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// addr is one of the daemon's addresses: <repo>[+<num>][+<extra>]@domain.
func (d *Daemon) addr(repo string, num int, extra string) string {
	local := repo
	if num > 0 {
		local += "+" + strconv.Itoa(num)
	}
	if extra != "" {
		local += "+" + extra
	}
	return local + "@" + d.conf.Domain
}

// listID is the List-Id of a repository's mail.
func (d *Daemon) listID(repo string) string { return repo + "." + d.conf.Domain }

// letter is a mail of a thread to write, and to whom: a message relayed,
// or a notice of the daemon's own. It is queued in the outbox, in the
// transaction that files what it is of, and written as the outbox comes
// to it, out of any: reading the message, signing and keeping what is
// sent hold up no one.
type letter struct {
	Repo string `json:"repo"` // the repository's name
	// RepoID is its ID, what its unsubscribe tokens are of; "" in a letter
	// queued before there were any.
	RepoID string `json:"repo_id,omitempty"`
	Num    int    `json:"num"`
	// Root is the thread's first Message-ID, and Subject what a notice
	// replies to.
	Root    string `json:"root,omitempty"`
	Subject string `json:"subject,omitempty"`

	// A message relayed: its hash, in raw, its sender and whether it is
	// verified.
	Hash     string     `json:"hash,omitempty"`
	From     api.Person `json:"from"`
	Verified bool       `json:"verified,omitempty"`
	// A notice: its text, and the address it is to (the thread's own, for
	// one to its subscribers).
	Text string `json:"text,omitempty"`
	Addr string `json:"addr,omitempty"`

	// To are the addresses it is sent to.
	To []string `json:"to"`
}

// letterOf is a letter of thread t of the repository id, named name, to
// to.
func letterOf(id, name string, t *threadRec, to []string) letter {
	return letter{Repo: name, RepoID: id, Num: t.Num, Root: t.Root, Subject: subjectOf(t), To: to}
}

// write writes l, and keeps it in sent: its hash.
func (d *Daemon) write(l letter) (string, error) {
	var out []byte
	var err error
	if l.Hash != "" {
		raw, rerr := d.store.read("raw", l.Hash)
		if rerr != nil {
			return "", permanent{rerr}
		}
		out, err = d.relay(raw, l)
	} else {
		out, err = d.notice(l, d.now())
	}
	if err != nil {
		return "", permanent{err} // it would not be written the next time either
	}
	return d.store.keep("sent", out)
}

// relay is the message raw, of the letter l, as it is mailed on to the
// thread's subscribers: from the thread's address, in the name of its
// sender, replies to the thread, and its body untouched.
func (d *Daemon) relay(raw []byte, l letter) ([]byte, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	h, err := textproto.ReadHeader(br)
	if err != nil {
		return nil, err
	}
	// What says who wrote it, when, and of what, and how its body is
	// written; the rest, how it came and whom else it was to, and where
	// replies were to go, are the daemon's to say now.
	for f := h.Fields(); f.Next(); {
		if !exported(f.Key()) {
			f.Del()
		}
	}
	list := d.addr(l.Repo, l.Num, "")
	mh := mail.Header{}
	mh.Header.Header = h
	name := l.From.String() + " via " + l.Repo
	if !l.Verified {
		name = l.From.String() + " (unverified) via " + l.Repo
	}
	mh.SetAddressList("From", []*mail.Address{{Name: name, Address: list}})
	mh.SetAddressList("Reply-To", []*mail.Address{{Address: list}})
	mh.SetAddressList("To", []*mail.Address{{Name: l.Repo + " #" + strconv.Itoa(l.Num), Address: list}})
	d.listFields(&mh, l.Repo, l.Num)
	mh.Set("X-Original-From", (&mail.Address{Name: l.From.Name, Address: l.From.Addr}).String())
	var b bytes.Buffer
	if err := textproto.WriteHeader(&b, mh.Header.Header); err != nil {
		return nil, err
	}
	if _, err := io.Copy(&b, br); err != nil {
		return nil, err
	}
	return d.sign(b.Bytes())
}

// listFields sets the fields of a list's mail, and the one by which the
// daemon knows its own. List-Unsubscribe is each address's own, set as it
// is sent (see sendMail).
func (d *Daemon) listFields(h *mail.Header, repo string, num int) {
	h.Set("List-Id", "<"+d.listID(repo)+">")
	h.Set("List-Post", "<mailto:"+d.addr(repo, num, "")+">")
	h.Set("Precedence", "list")
	h.Set("X-Sshtash-Loop", d.listID(repo))
}

// notice is the letter l, a notice of the daemon's own: its text, in reply
// to the thread's first message.
func (d *Daemon) notice(l letter, now time.Time) ([]byte, error) {
	var h mail.Header
	list := d.addr(l.Repo, l.Num, "")
	h.SetAddressList("From", []*mail.Address{{Name: l.Repo, Address: list}})
	h.SetAddressList("To", []*mail.Address{{Address: l.Addr}})
	h.SetAddressList("Reply-To", []*mail.Address{{Address: list}})
	h.SetSubject("Re: " + l.Subject)
	h.SetDate(now)
	if err := h.GenerateMessageIDWithHostname(d.conf.Domain); err != nil {
		return nil, err
	}
	if l.Root != "" && !strings.HasPrefix(l.Root, "sha256:") {
		h.SetMsgIDList("In-Reply-To", []string{l.Root})
		h.SetMsgIDList("References", []string{l.Root})
	}
	h.Set("Auto-Submitted", "auto-generated")
	d.listFields(&h, l.Repo, l.Num)
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	var b bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&b, h)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, strings.ReplaceAll(l.Text, "\n", "\r\n")); err != nil {
		return nil, err
	}
	if err := w.Close(); err != nil {
		return nil, err
	}
	return d.sign(b.Bytes())
}

// subjectOf is the subject the thread's notices reply to.
func subjectOf(t *threadRec) string {
	if len(t.Messages) > 0 && t.Messages[0].Subject != "" {
		return t.Messages[0].Subject
	}
	return t.Title
}

// unsubToken is the token that unsubscribes addr from thread num of the
// repository id: made with the store's secret, so that only who was mailed
// it has it, and none is kept.
func (d *Daemon) unsubToken(id string, num int, addr string) string {
	mac := hmac.New(sha256.New, d.store.secret)
	_, _ = fmt.Fprintf(mac, "%s\x00%d\x00%s", id, num, strings.ToLower(addr))
	return hex.EncodeToString(mac.Sum(nil))[:24]
}

// unsubAddr is the address that unsubscribes addr from thread num of the
// repository id, named name: with its token, if id is known.
func (d *Daemon) unsubAddr(id, name string, num int, addr string) string {
	if id == "" {
		return d.addr(name, num, "unsubscribe")
	}
	return d.addr(name, num, "unsubscribe+"+d.unsubToken(id, num, addr))
}

// opened is the notice the sender of a new thread is sent.
func (d *Daemon) opened(id, repo string, t *threadRec, sender string) string {
	what := "issue"
	if t.Kind == api.Patch {
		what = "patch"
	}
	return fmt.Sprintf(`Thank you: your %s is #%d of %s.

Replies to this mail, or mail to %s, are added to it, and mailed
to those who wrote to it.

Mail %s to be mailed no more of it.
`, what, t.Num, repo, d.addr(repo, t.Num, ""), d.unsubAddr(id, repo, t.Num, sender))
}

// signer is the key to sign what is sent with, nil if none.
func loadSigner(path string) (crypto.Signer, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, err
	}
	block, _ := pem.Decode(raw)
	if block == nil {
		return nil, fmt.Errorf("%s: no PEM in it", path)
	}
	if k, err := x509.ParsePKCS8PrivateKey(block.Bytes); err == nil {
		if s, ok := k.(crypto.Signer); ok {
			return s, nil
		}
	}
	if k, err := x509.ParsePKCS1PrivateKey(block.Bytes); err == nil {
		return k, nil
	}
	return nil, errors.New(path + ": not a PKCS#8 or PKCS#1 private key")
}

// signedFields are the fields a signature is of, each listed twice: once
// more than a mail has them, so that one put over it breaks the signature
// (RFC 6376, 8.15), as one put in where the mail had none does. Not
// List-Unsubscribe, which sendMail puts on after signing.
var signedFields = func() []string {
	k := []string{
		"From", "Sender", "Reply-To", "To", "Cc", "Subject", "Date", "Message-ID", "In-Reply-To", "References",
		"List-Id", "List-Post", "Auto-Submitted", "MIME-Version", "Content-Type", "Content-Transfer-Encoding",
	}
	return append(k, k...)
}()

// sign signs raw with DKIM, if the daemon is to.
func (d *Daemon) sign(raw []byte) ([]byte, error) {
	if d.signer == nil {
		return raw, nil
	}
	var b bytes.Buffer
	err := dkim.Sign(&b, bytes.NewReader(raw), &dkim.SignOptions{
		Domain: d.conf.Domain, Selector: d.conf.Send.DKIM.Selector, Signer: d.signer,
		HeaderCanonicalization: dkim.CanonicalizationRelaxed, BodyCanonicalization: dkim.CanonicalizationRelaxed,
		HeaderKeys: signedFields,
	})
	return b.Bytes(), err
}
