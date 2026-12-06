// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package daemon is sshtash-mail, the mail plugin's daemon: it takes the
// mail sent to repositories, over SMTP or LMTP, keeps every message as it
// came, files each in its repository's issues and patches, numbered #1,
// #2, … in one sequence, mails each on to those who follow its thread and
// tells the admin's hooks of it, and answers sshtash, which asks it over a
// socket what there is (see package api).
//
// A message is verified if DKIM, or SPF, says it is its From's. One that is
// not is kept and shown, marked so, but not mailed on: only the admin is
// told of it. The admin hides what is unwanted, or spam: spam hides what
// its sender mails from then on, too.
package daemon

import (
	"context"
	"crypto"
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"
	"net/url"
	"sync"
	"time"

	"github.com/emersion/go-smtp"

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/remote"
)

// Daemon is sshtash-mail.
type Daemon struct {
	conf  *Config
	store *store
	feed  *remote.Feed
	log   *slog.Logger
	ctx   context.Context // the daemon's, done as it stops

	resolver  resolver
	now       func() time.Time
	send      func(ctx context.Context, from, to string, raw []byte) error
	http      *http.Client
	signer    crypto.Signer
	tlsConfig *tls.Config

	wake chan struct{} // the outbox is to be looked at
	// outbox is the jobs being done (see sendDue).
	outbox outboxRun
	// reading holds a slot for each message being read and taken, over
	// SMTP or LMTP: so many at most are in memory at once.
	reading chan struct{}
}

// New is the daemon of conf, its store opened.
func New(conf *Config, log *slog.Logger) (*Daemon, error) {
	d := &Daemon{
		conf: conf, feed: remote.NewFeed(), log: log, ctx: context.Background(),
		resolver: net.DefaultResolver, now: time.Now, http: &http.Client{Timeout: hookTimeout},
		wake: make(chan struct{}, 1), reading: make(chan struct{}, conf.Limits.Reading),
	}
	d.send = d.smarthost
	if s := conf.Send; s != nil && s.DKIM != nil {
		signer, err := loadSigner(string(s.DKIM.KeyFile))
		if err != nil {
			return nil, fmt.Errorf("send.dkim: %w", err)
		}
		d.signer = signer
	}
	if conf.SMTP.TLSCert != "" {
		cert, err := tls.LoadX509KeyPair(string(conf.SMTP.TLSCert), string(conf.SMTP.TLSKey))
		if err != nil {
			return nil, fmt.Errorf("smtp: %w", err)
		}
		d.tlsConfig = &tls.Config{Certificates: []tls.Certificate{cert}, MinVersion: tls.VersionTLS12}
	}
	st, err := openStore(string(conf.Data))
	if err != nil {
		return nil, err
	}
	d.store = st
	return d, nil
}

// Close closes the store.
func (d *Daemon) Close() error { return d.store.close() }

// publish puts ev on the feed.
func (d *Daemon) publish(ev api.Event) {
	if _, err := d.feed.Publish(ev); err != nil {
		d.log.Error("Could not publish an event", "error", err)
	}
}

// Run serves until ctx is done: sshtash at the socket, mail at the SMTP
// and LMTP addresses, and the outbox.
func (d *Daemon) Run(ctx context.Context) error {
	ctx, cancel := context.WithCancel(ctx)
	defer cancel()
	d.ctx = ctx

	sock, err := remote.Listen(d.conf.Socket)
	if err != nil {
		return err
	}
	type server interface{ Close() error }
	var servers []server
	var listeners []net.Listener
	closeAll := func() {
		for _, s := range servers {
			_ = s.Close()
		}
		for _, l := range listeners {
			_ = l.Close()
		}
	}
	listeners = append(listeners, sock)
	if d.conf.SMTP.Listen != "" {
		l, err := net.Listen("tcp", d.conf.SMTP.Listen)
		if err != nil {
			closeAll()
			return fmt.Errorf("smtp.listen: %w", err)
		}
		listeners = append(listeners, limit(l, d.conf.SMTP.MaxConnections, d.conf.SMTP.MaxTotal))
	}
	var lmtp net.Listener
	if d.conf.SMTP.LMTP != "" {
		network, addr := "tcp", d.conf.SMTP.LMTP
		if u, err := url.Parse(addr); err == nil && u.Scheme == "unix" {
			network, addr = "unix", u.Path
		}
		if lmtp, err = net.Listen(network, addr); err != nil {
			closeAll()
			return fmt.Errorf("smtp.lmtp: %w", err)
		}
		listeners = append(listeners, lmtp)
	}

	var wg sync.WaitGroup
	errs := make(chan error, 4)
	hs := &http.Server{Handler: d.Handler(), ReadHeaderTimeout: 10 * time.Second}
	servers = append(servers, hs)
	wg.Go(func() { errs <- ignoreClosed(hs.Serve(sock)) })
	for _, l := range listeners[1:] {
		s := d.newSMTP(l == lmtp)
		servers = append(servers, s)
		wg.Go(func() { errs <- ignoreClosed(s.Serve(l)) })
	}
	wg.Go(func() { d.runOutbox(ctx) })
	wg.Go(func() {
		t := time.NewTicker(time.Hour)
		defer t.Stop()
		for {
			if err := d.pruneTokens(); err != nil {
				d.log.Error("Could not prune the bounce tokens", "error", err)
			}
			select {
			case <-ctx.Done():
				return
			case <-t.C:
			}
		}
	})
	d.log.Info("Serving", "socket", d.conf.Socket, "smtp", d.conf.SMTP.Listen, "lmtp", d.conf.SMTP.LMTP, "domain", d.conf.Domain)

	var first error
	select {
	case <-ctx.Done():
	case first = <-errs:
	}
	cancel()
	closeAll()
	wg.Wait()
	return first
}

// ignoreClosed is err, a server's, unless it is of the server, or its
// listener, being closed.
func ignoreClosed(err error) error {
	if errors.Is(err, http.ErrServerClosed) || errors.Is(err, smtp.ErrServerClosed) || errors.Is(err, net.ErrClosed) {
		return nil
	}
	return err
}
