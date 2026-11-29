// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bufio"
	"bytes"
	"crypto"
	"crypto/x509"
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

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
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

// dropped are the fields a relayed message loses: who it was to and from,
// and how it came, which are the daemon's now.
var dropped = []string{
	"From", "Sender", "Reply-To", "To", "Cc", "Bcc", "Return-Path", "Received", "Authentication-Results",
	"DKIM-Signature", "ARC-Seal", "ARC-Message-Signature", "ARC-Authentication-Results", "Delivered-To",
	"X-Original-To", "List-Id", "List-Unsubscribe", "List-Unsubscribe-Post", "List-Post", "List-Archive",
	"Precedence", "X-Sshtash-Loop", "Received-SPF", "Return-Receipt-To", "Disposition-Notification-To",
}

// relay is the message raw, of thread t of the repository repo, as it is
// mailed on to the thread's subscribers: from the thread's address, in
// the name of its sender, replies to the thread, and its body untouched.
func (d *Daemon) relay(raw []byte, repo string, t *threadRec, from api.Person, verified bool) ([]byte, error) {
	br := bufio.NewReader(bytes.NewReader(raw))
	h, err := textproto.ReadHeader(br)
	if err != nil {
		return nil, err
	}
	for _, k := range dropped {
		h.Del(k)
	}
	list := d.addr(repo, t.Num, "")
	mh := mail.Header{}
	mh.Header.Header = h
	name := from.String() + " via " + repo
	if !verified {
		name = from.String() + " (unverified) via " + repo
	}
	mh.SetAddressList("From", []*mail.Address{{Name: name, Address: list}})
	mh.SetAddressList("Reply-To", []*mail.Address{{Address: list}})
	mh.SetAddressList("To", []*mail.Address{{Name: repo + " #" + strconv.Itoa(t.Num), Address: list}})
	d.listFields(&mh, repo, t.Num)
	mh.Set("X-Original-From", (&mail.Address{Name: from.Name, Address: from.Addr}).String())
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
// daemon knows its own.
func (d *Daemon) listFields(h *mail.Header, repo string, num int) {
	h.Set("List-Id", "<"+d.listID(repo)+">")
	h.Set("List-Unsubscribe", "<mailto:"+d.addr(repo, num, "unsubscribe")+">")
	h.Set("List-Post", "<mailto:"+d.addr(repo, num, "")+">")
	h.Set("Precedence", "list")
	h.Set("X-Sshtash-Loop", d.listID(repo))
}

// notice is a mail of the daemon's own about thread t, to to: its text, in
// reply to the thread's first message.
func (d *Daemon) notice(repo string, t *threadRec, to string, text string, now time.Time) ([]byte, error) {
	var h mail.Header
	list := d.addr(repo, t.Num, "")
	h.SetAddressList("From", []*mail.Address{{Name: repo, Address: list}})
	h.SetAddressList("To", []*mail.Address{{Address: to}})
	h.SetAddressList("Reply-To", []*mail.Address{{Address: list}})
	h.SetSubject("Re: " + subjectOf(t))
	h.SetDate(now)
	if err := h.GenerateMessageIDWithHostname(d.conf.Domain); err != nil {
		return nil, err
	}
	if t.Root != "" && !strings.HasPrefix(t.Root, "sha256:") {
		h.SetMsgIDList("In-Reply-To", []string{t.Root})
		h.SetMsgIDList("References", []string{t.Root})
	}
	h.Set("Auto-Submitted", "auto-generated")
	d.listFields(&h, repo, t.Num)
	h.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	var b bytes.Buffer
	w, err := mail.CreateSingleInlineWriter(&b, h)
	if err != nil {
		return nil, err
	}
	if _, err := io.WriteString(w, strings.ReplaceAll(text, "\n", "\r\n")); err != nil {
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

// opened is the notice the sender of a new thread is sent.
func (d *Daemon) opened(repo string, t *threadRec) string {
	what := "issue"
	if t.Kind == api.Patch {
		what = "patch"
	}
	return fmt.Sprintf(`Thank you: your %s is #%d of %s.

Replies to this mail, or mail to %s, are added to it, and mailed
to those who wrote to it.

Mail %s to be mailed no more of it.
`, what, t.Num, repo, d.addr(repo, t.Num, ""), d.addr(repo, t.Num, "unsubscribe"))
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

// sign signs raw with DKIM, if the daemon is to.
func (d *Daemon) sign(raw []byte) ([]byte, error) {
	if d.signer == nil {
		return raw, nil
	}
	var b bytes.Buffer
	err := dkim.Sign(&b, bytes.NewReader(raw), &dkim.SignOptions{
		Domain: d.conf.Domain, Selector: d.conf.Send.DKIM.Selector, Signer: d.signer,
		HeaderCanonicalization: dkim.CanonicalizationRelaxed, BodyCanonicalization: dkim.CanonicalizationRelaxed,
		HeaderKeys: []string{"From", "To", "Subject", "Date", "Message-ID", "In-Reply-To", "References", "List-Id"},
	})
	return b.Bytes(), err
}
