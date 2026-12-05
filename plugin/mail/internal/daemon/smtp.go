// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-smtp"
	bolt "go.etcd.io/bbolt"
)

// maxRecipients is how many of the daemon's addresses one message may be
// to.
const maxRecipients = 10

// maxReading is how many messages are read and taken at once, each up to
// MaxSize in memory: one more waits its turn, as long as its client may
// be waited on.
const maxReading = 8

var (
	errNoRelay = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: "Not a domain mail is taken for here"}
	errNoRepo  = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 1, 1}, Message: "No such repository"}
	errNoNum   = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 1, 1}, Message: "No such issue or patch"}
	errTooBig  = &smtp.SMTPError{Code: 552, EnhancedCode: smtp.EnhancedCode{5, 3, 4}, Message: "Message too large"}
	errNoRcpt  = &smtp.SMTPError{Code: 554, EnhancedCode: smtp.EnhancedCode{5, 5, 1}, Message: "No valid recipients"}
	errTemp    = &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 0}, Message: "Could not take the message now: try again later"}
	errBusy    = &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 3, 2}, Message: "Too busy to take the message now: try again later"}
)

// newSMTP is the daemon's SMTP (or LMTP) server.
func (d *Daemon) newSMTP(lmtp bool) *smtp.Server {
	s := smtp.NewServer(smtp.BackendFunc(func(c *smtp.Conn) (smtp.Session, error) {
		sess := &session{d: d, ctx: d.ctx, helo: c.Hostname()}
		if !lmtp {
			if a, ok := c.Conn().RemoteAddr().(*net.TCPAddr); ok {
				sess.ip = a.IP
			}
		}
		return sess, nil
	}))
	s.LMTP = lmtp
	s.Domain = d.conf.Domain
	s.MaxRecipients = maxRecipients
	s.MaxMessageBytes = int64(d.conf.MaxSize)
	s.ReadTimeout = time.Duration(d.conf.SMTP.Timeout)
	s.WriteTimeout = time.Duration(d.conf.SMTP.Timeout)
	s.EnableSMTPUTF8 = true
	s.ErrorLog = discardLog{}
	if !lmtp && d.tlsConfig != nil {
		s.TLSConfig = d.tlsConfig
	}
	return s
}

type discardLog struct{}

func (discardLog) Printf(string, ...any) {}
func (discardLog) Println(...any)        {}

// session is an SMTP session: a message, or several in turn.
type session struct {
	d    *Daemon
	ctx  context.Context
	ip   net.IP
	helo string
	from string
	to   []rcpt
}

func (s *session) Reset()        { s.from, s.to = "", nil }
func (s *session) Logout() error { return nil }

func (s *session) Mail(from string, _ *smtp.MailOptions) error {
	s.from = from
	return nil
}

func (s *session) Rcpt(to string, _ *smtp.RcptOptions) error {
	r, err := s.d.recipient(to)
	if err != nil {
		return err
	}
	s.to = append(s.to, r)
	return nil
}

func (s *session) Data(r io.Reader) error {
	if len(s.to) == 0 {
		return errNoRcpt
	}
	wait := time.NewTimer(time.Duration(s.d.conf.SMTP.Timeout))
	defer wait.Stop()
	select {
	case s.d.reading <- struct{}{}:
		defer func() { <-s.d.reading }()
	case <-wait.C:
		return errBusy
	case <-s.ctx.Done():
		return errTemp
	}
	var b bytes.Buffer
	n, err := io.Copy(&b, io.LimitReader(r, int64(s.d.conf.MaxSize)+1))
	if err != nil {
		return err
	}
	if n > int64(s.d.conf.MaxSize) {
		return errTooBig
	}
	env := envelope{MailFrom: s.from, Rcpts: s.to, IP: s.ip, Helo: s.helo}
	if err := s.d.ingest(s.ctx, env, b.Bytes()); err != nil {
		var refused *smtp.SMTPError
		if errors.As(err, &refused) {
			return refused
		}
		s.d.log.Error("Could not take a message", "error", err)
		return errTemp
	}
	return nil
}

// recipient reads to, an address of the daemon's (see rcpt), and checks it
// is one mail is taken at.
func (d *Daemon) recipient(to string) (rcpt, error) {
	local, domain, ok := strings.Cut(to, "@")
	if !ok || !strings.EqualFold(strings.TrimSuffix(domain, "."), d.conf.Domain) {
		return rcpt{}, errNoRelay
	}
	parts := strings.Split(local, "+")
	if strings.EqualFold(parts[0], "bounces") && len(parts) == 2 && isToken(parts[1]) {
		return rcpt{Addr: to, Bounce: strings.ToLower(parts[1])}, nil
	}
	r := rcpt{Addr: to, Name: parts[0]}
	for _, p := range parts[1:] {
		switch n, err := strconv.Atoi(p); {
		case r.Unsubscribe && r.Token == "" && r.Num != 0:
			r.Token = strings.ToLower(p) // after unsubscribe, of a thread
		case strings.EqualFold(p, "unsubscribe") && !r.Unsubscribe:
			r.Unsubscribe = true
		case err == nil && n > 0 && r.Num == 0:
			r.Num = n
		default:
			return rcpt{}, errNoRepo
		}
	}
	err := d.store.db.View(func(tx *bolt.Tx) error {
		id, repo, ok, err := repoByName(tx, r.Name)
		switch {
		case err != nil:
			return err
		case !ok || !repo.Public:
			return errNoRepo
		}
		r.Repo, r.Name = id, repo.Name
		if r.Num != 0 {
			if _, ok, err := getThread(tx, id, r.Num); err != nil {
				return err
			} else if !ok {
				return errNoNum
			}
		}
		return nil
	})
	var se *smtp.SMTPError
	if err != nil && !errors.As(err, &se) {
		d.log.Error("Could not read the repositories", "error", err)
		return rcpt{}, errTemp
	}
	return r, err
}

// isToken reports whether s is a token sendMail makes: 12 bytes in hex.
// What is not is no bounce: a repository named bounces may be mailed at
// bounces+<n>, as any other.
func isToken(s string) bool {
	if len(s) != 24 {
		return false
	}
	_, err := hex.DecodeString(s)
	return err == nil
}

// limitListener is l, taking at most max connections from one source at
// once (see source), and total from all: those over either are closed as
// they come.
type limitListener struct {
	net.Listener
	max, total int
	mu         sync.Mutex
	open       map[string]int
	all        int
}

func limit(l net.Listener, perSource, total int) net.Listener {
	return &limitListener{Listener: l, max: perSource, total: total, open: map[string]int{}}
}

// source is whom a connection from addr is counted against: its IP
// address, or an IPv6 address's /64, which one host may have all of.
func source(addr net.Addr) string {
	host, _, err := net.SplitHostPort(addr.String())
	if err != nil {
		return addr.String()
	}
	ip, err := netip.ParseAddr(host)
	if err != nil {
		return host
	}
	ip = ip.Unmap()
	if ip.Is6() {
		p, _ := ip.Prefix(64)
		return p.String()
	}
	return ip.String()
}

func (l *limitListener) Accept() (net.Conn, error) {
	for {
		c, err := l.Listener.Accept()
		if err != nil {
			return nil, err
		}
		src := source(c.RemoteAddr())
		l.mu.Lock()
		if l.open[src] >= l.max || l.all >= l.total {
			l.mu.Unlock()
			_ = c.SetWriteDeadline(time.Now().Add(time.Second))
			_, _ = io.WriteString(c, "421 4.7.0 Too many connections: try again later\r\n")
			_ = c.Close()
			continue
		}
		l.open[src]++
		l.all++
		l.mu.Unlock()
		return &limitConn{Conn: c, done: func() {
			l.mu.Lock()
			l.all--
			if l.open[src]--; l.open[src] <= 0 {
				delete(l.open, src)
			}
			l.mu.Unlock()
		}}, nil
	}
}

type limitConn struct {
	net.Conn
	once sync.Once
	done func()
}

func (c *limitConn) Close() error {
	c.once.Do(c.done)
	return c.Conn.Close()
}
