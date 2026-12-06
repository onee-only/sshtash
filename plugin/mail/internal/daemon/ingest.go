// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"context"
	"crypto/hmac"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"net"
	"slices"
	"strconv"
	"strings"
	"time"

	"github.com/emersion/go-smtp"
	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/message"
)

// envelope is how a message came: from whom the SMTP session said, to
// which of the daemon's addresses, from where.
type envelope struct {
	MailFrom string
	Rcpts    []rcpt
	IP       net.IP // nil over LMTP: SPF is not asked
	Helo     string
}

// rcpt is an address of the daemon's a message is to:
//
//	<repo>@domain                 the repository: a new thread, or a reply
//	<repo>+<n>@domain             its thread n
//	<repo>+<n>+unsubscribe@domain no more mail of thread n to the sender
//	<repo>+<n>+unsubscribe+<token>@domain
//	                              no more of it to the address mailed the
//	                              token, whoever sends it (see unsubToken)
//	<repo>+unsubscribe@domain     no more mail of the repository's threads
//	bounces+<token>@domain        a bounce of a mail the daemon sent
type rcpt struct {
	Addr        string
	Repo        string // its ID
	Name        string
	Num         int
	Unsubscribe bool
	Token       string // the unsubscribe token, if any
	Bounce      string // the token
}

// maxPatches is the most patches a series may have: a message of one said
// to have more is filed as a comment, not as a patch with as many places
// kept for the others.
const maxPatches = 1000

// isPatch reports whether m is filed as a patch.
func isPatch(m *message.Message) bool {
	return m.Patch != nil && m.Prefix.Index <= maxPatches && m.Prefix.Total <= maxPatches
}

// seriesWait is how long the hooks wait for a series' patches to come,
// before they are told it opened, and commentWait how long they wait for
// more comments on a thread, to be told of them at once.
const (
	seriesWait  = 5 * time.Minute
	commentWait = time.Minute
)

// ingest takes a message: keeps it, as it came, and files it in the
// threads of the repositories it is to, mailing and telling of it as it
// should.
func (d *Daemon) ingest(ctx context.Context, env envelope, raw []byte) error {
	m, err := message.Parse(raw)
	if err != nil {
		// Unread, it could be taken by no repository: nor be any's.
		d.log.Info("Refused a message that could not be read", "from", env.MailFrom, "error", err)
		return errUnread
	}
	a := check(ctx, d.resolver, raw, m, env.IP, env.Helo, env.MailFrom)
	if a.Temp {
		// Taken now, it would be its sender's for good or not, as the DNS
		// failed to say: the sender tries again (RFC 7208, 8.6).
		d.log.Info("Put off a message whose sender could not be looked up", "from", env.MailFrom)
		return errVerifyLater
	}
	taken, refused, err := d.taken(env.Rcpts, m, a)
	if err != nil {
		return err
	}
	if len(taken) == 0 {
		d.log.Info("Refused a message", "from", env.MailFrom, "why", refused[0])
		return &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 7, 1}, Message: refused[0]}
	}
	if len(refused) > 0 {
		d.log.Info("Refused a message for some of its recipients", "from", env.MailFrom, "why", strings.Join(refused, "; "))
	}
	env.Rcpts = taken

	sum := sha256.Sum256(raw)
	digest := hex.EncodeToString(sum[:])
	if again, err := d.sentAgain(env.Rcpts, m, digest); err != nil || again {
		return err // had already, every recipient: not kept again
	}
	received := d.now()
	trace := fmt.Sprintf("Received: from %s (%s) by %s (sshtash-mail) with %s; %s\r\nAuthentication-Results: %s\r\n",
		env.Helo, ipString(env.IP), d.conf.Domain, map[bool]string{true: "ESMTP", false: "LMTP"}[env.IP != nil],
		received.Format(time.RFC1123Z), a.results(d.conf.Domain))
	kept := append([]byte(trace), raw...)
	hash, err := d.store.keep("raw", kept)
	if err != nil {
		return fmt.Errorf("could not keep the message: %w", err)
	}
	log := d.log.With("message", hash[:12], "from", env.MailFrom)
	for _, r := range env.Rcpts {
		if r.Bounce != "" {
			d.bounced(r.Bounce, m)
		}
	}

	var events []api.Event
	err = d.store.db.Update(func(tx *bolt.Tx) error {
		events = events[:0]
		for _, r := range env.Rcpts {
			if r.Bounce != "" {
				continue
			}
			ev, err := d.file(tx, r, m, a, hash, digest, received)
			if err != nil {
				return err
			}
			if ev != nil {
				events = append(events, *ev)
			}
		}
		return nil
	})
	if err != nil {
		return fmt.Errorf("could not file the message: %w", err)
	}
	for _, ev := range events {
		log.Info("Filed", "repo", ev.Repo, "thread", ev.Num, "event", ev.Event, "verified", a.Verified)
		d.publish(ev)
	}
	d.wakeOutbox()
	return nil
}

// errVerifyLater puts off a message whose sender could not be looked up
// for now.
var errVerifyLater = &smtp.SMTPError{Code: 451, EnhancedCode: smtp.EnhancedCode{4, 4, 3}, Message: "Could not look up whether the message is its sender's: try again later"}

// errUnread refuses a message that could not be read.
var errUnread = &smtp.SMTPError{Code: 550, EnhancedCode: smtp.EnhancedCode{5, 6, 0}, Message: "The message could not be read"}

// sentAgain reports whether every recipient but a bounce's has had m, the
// message of digest, already.
func (d *Daemon) sentAgain(rcpts []rcpt, m *message.Message, digest string) (bool, error) {
	again := false
	err := d.store.db.View(func(tx *bolt.Tx) error {
		for _, r := range rcpts {
			if r.Bounce != "" || r.Unsubscribe {
				return nil
			}
			ok, err := sentAgain(tx, r.Repo, m.MessageID, digest)
			if err != nil || !ok {
				return err
			}
		}
		again = true
		return nil
	})
	return again && len(rcpts) > 0, err
}

// sentAgain reports whether the repository repo has had the message of
// digest, Message-ID id, already: a message of that Message-ID that is it,
// or is one kept before its digest was; or one known by the digest.
func sentAgain(tx *bolt.Tx, repo, id, digest string) (bool, error) {
	if threadOf(tx, repo, "sha256:"+digest) != 0 {
		return true, nil
	}
	num := threadOf(tx, repo, id)
	if id == "" || num == 0 {
		return false, nil
	}
	t, ok, err := getThread(tx, repo, num)
	if err != nil || !ok {
		return false, err
	}
	for _, ref := range t.Messages {
		if ref.MessageID == id {
			return ref.Digest == "" || ref.Digest == digest, nil
		}
	}
	return false, nil
}

func ipString(ip net.IP) string {
	if ip == nil {
		return "local"
	}
	return ip.String()
}

// file files m, to r, in its repository's threads, and returns what
// happened, nil if nothing did.
// taken is the recipients of m, from a's sender, whose repositories take
// it, and why the others refuse it.
func (d *Daemon) taken(rcpts []rcpt, m *message.Message, a auth) (taken []rcpt, refused []string, err error) {
	admin := a.Verified && d.conf.isAdmin(m.From.Addr)
	err = d.store.db.View(func(tx *bolt.Tx) error {
		for _, r := range rcpts {
			why, err := refuses(tx, r, m, admin, a.Verified)
			if err != nil {
				return err
			}
			if why == "" {
				taken = append(taken, r)
			} else {
				refused = append(refused, why)
			}
		}
		return nil
	})
	if err != nil {
		return nil, nil, fmt.Errorf("could not read the repositories: %w", err)
	}
	return taken, refused, nil
}

// maxThreadMessages is the most messages a thread takes: past it, a
// message is refused, to be sent to another. Each message more costs the
// whole thread written again.
const maxThreadMessages = 1000

// refuses is why r's repository does not take m, "" if it does: as
// Accepts has it, but that a reply to a thread of it, a new version of a
// series of it by its author (see revises), and what the admin mails, it
// takes whatever it is; but no thread takes more than maxThreadMessages.
// verified is whether m's sender is who it says.
func refuses(tx *bolt.Tx, r rcpt, m *message.Message, admin, verified bool) (string, error) {
	if r.Bounce != "" || r.Unsubscribe {
		return "", nil
	}
	num := r.Num
	if num == 0 {
		num = threadOf(tx, r.Repo, append(slices.Clone(m.References), m.InReplyTo...)...)
	}
	var thread *threadRec
	if num != 0 {
		t, ok, err := getThread(tx, r.Repo, num)
		if err != nil {
			return "", err
		}
		if ok && len(t.Messages) >= maxThreadMessages {
			return fmt.Sprintf("#%d has as many messages as a thread takes: start another", num), nil
		}
		if ok {
			thread = t
		}
	}
	if admin {
		return "", nil
	}
	repo, ok, err := getRepo(tx, r.Repo)
	if err != nil || !ok {
		return "", err // gone since the RCPT: file's
	}
	accepts := repo.Accepts.OrNone()
	if accepts == api.AcceptsAll || (accepts == api.AcceptsIssues && !isPatch(m)) || thread != nil {
		return "", nil
	}
	if isPatch(m) && m.Prefix.Version > 1 {
		if t, err := sameSeries(tx, r.Repo, m); err != nil || (t != nil && revises(t, m, admin, verified)) {
			return "", err
		}
	}
	if accepts == api.AcceptsIssues {
		return repo.Name + " takes issues by mail, not patches", nil
	}
	return repo.Name + " takes no new issues or patches by mail", nil
}

// file files m, taken for r, in its repository's thread, and is the feed's
// event of it: nil for none (sent again, or kept, that is all).
func (d *Daemon) file(tx *bolt.Tx, r rcpt, m *message.Message, a auth, hash, digest string, received time.Time) (*api.Event, error) {
	repo, ok, err := getRepo(tx, r.Repo)
	if err != nil || !ok || repo.Gone || !repo.Public {
		return nil, err // made private, or gone, since the RCPT
	}
	if r.Unsubscribe {
		return nil, d.unsubscribe(tx, r, m, a)
	}
	ref, err := d.reference(tx, r, m, a, hash, digest, received)
	if err != nil || ref == nil {
		return nil, err
	}
	auto := ref.Kind == api.Auto
	t, opened, err := threadFor(tx, r, &repo, m, *ref)
	if err != nil || t == nil {
		return nil, err
	}
	event := t.add(m, ref, opened, hash, received)
	if err := putThread(tx, r.Repo, t); err != nil {
		return nil, err
	}
	if err := putJSON(tx.Bucket(bucketRepos), []byte(r.Repo), repo); err != nil {
		return nil, err
	}
	if err := tx.Bucket(bucketMsgIDs).Put(msgIDKey(r.Repo, ref.MessageID), []byte(strconv.Itoa(t.Num))); err != nil {
		return nil, err
	}
	if auto || ref.Hidden != "" || t.Hidden != "" {
		// Not mailed on, nor told the hooks: of a thread hidden, too.
		return d.event(tx, r.Repo, t, api.Commented)
	}

	// The event the message is of, for the hooks: a patch of a series
	// that opened, or was revised, is of that.
	hookEvent := event
	if hookEvent == "" {
		hookEvent = api.Revised
		if len(t.Series) == 1 {
			hookEvent = api.Opened
		}
	}
	if err := d.tell(tx, r.Repo, &repo, t, *ref, m, hookEvent, a.Verified, received); err != nil {
		return nil, err
	}
	return d.event(tx, r.Repo, t, hookEvent)
}

// reference is m as its thread lists it: who sent it, and whether it is
// the admin's, verified, hidden as its sender's mail is, or an automatic
// reply. It is nil if m was had already: sent again.
func (d *Daemon) reference(tx *bolt.Tx, r rcpt, m *message.Message, a auth, hash, digest string, received time.Time) (*msgRef, error) {
	id := m.MessageID
	switch again, err := sentAgain(tx, r.Repo, id, digest); {
	case err != nil:
		return nil, err
	case again:
		return nil, nil // had already: sent again
	case id == "" || threadOf(tx, r.Repo, id) != 0:
		// Another's Message-ID, or none: it is known by what it is.
		id = "sha256:" + digest
	}
	admin := a.Verified && d.conf.isAdmin(m.From.Addr)
	sender, err := getSender(tx, m.From.Addr)
	if err != nil {
		return nil, err
	}
	var hidden api.Hidden
	if sender.Blocked && !admin {
		hidden = api.Spam
	}
	if a.Verified && sender.Bounces > 0 { // it is there: mail it again
		sender.Bounces = 0
		if err := putSender(tx, m.From.Addr, sender); err != nil {
			return nil, err
		}
	}
	ref := msgRef{
		Hash: hash, MessageID: id, Kind: api.Comment, From: m.From, Date: m.Date, Received: received,
		Subject: m.Subject, Verified: a.Verified, Admin: admin, Hidden: hidden, Digest: digest,
	}
	if ref.Date.IsZero() {
		ref.Date = received
	}
	if m.Auto || m.Loop != "" || strings.Contains(m.ListID, "."+d.conf.Domain) {
		ref.Kind = api.Auto
	}
	return &ref, nil
}

// threadFor is the thread of repo's that m, as ref, goes to: the one it
// replies to, or the series it revises, or else a new one (opened). It is
// nil for none: m is kept, that is all.
func threadFor(tx *bolt.Tx, r rcpt, repo *repoRec, m *message.Message, ref msgRef) (t *threadRec, opened bool, err error) {
	num := r.Num
	if num == 0 {
		num = threadOf(tx, r.Repo, append(slices.Clone(m.References), m.InReplyTo...)...)
	}
	if num != 0 {
		var ok bool
		if t, ok, err = getThread(tx, r.Repo, num); err != nil {
			return nil, false, err
		} else if !ok {
			t = nil
		}
	}
	if t != nil && len(t.Messages) >= maxThreadMessages+maxReading {
		// Past the cap by more than those taken at once: refused as they
		// were read (see refuses), but for some read together.
		return nil, false, nil
	}
	patch := isPatch(m)
	switch {
	case t == nil && ref.Kind == api.Auto:
		return nil, false, nil // an auto-reply to nothing of ours: kept, that is all
	case t == nil && patch && m.Prefix.Version > 1:
		// A new version not sent as a reply: of the open series of the
		// same title and author, if there is one, and it is theirs.
		if t, err = sameSeries(tx, r.Repo, m); err != nil {
			return nil, false, err
		}
		if t != nil && !revises(t, m, ref.Admin, ref.Verified) {
			t = nil
		}
	}
	if t == nil {
		return newThread(repo, m, ref, ref.Verified, patch), true, nil
	}
	return t, false, nil
}

// add files m, as ref, in t, which it opened if opened, and is the event
// it is of: "" for a patch of a series it did not revise. ref's Kind is
// what m is in t.
func (t *threadRec) add(m *message.Message, ref *msgRef, opened bool, hash string, received time.Time) string {
	auto := ref.Kind == api.Auto
	event := ""
	if opened {
		event = api.Opened
	}
	// A patch to a series that is not its author's, or is hidden, is a
	// comment on it: it changes none of the series.
	series := isPatch(m) && t.Kind == api.Patch && !auto && (opened || (ref.Hidden == "" && revises(t, m, ref.Admin, ref.Verified)))
	switch {
	case opened, auto:
	case series:
		if addVersion(t, m, received) {
			event = api.Revised
		}
	default:
		event = api.Commented
	}
	if series {
		ref.Kind, ref.Version, ref.Index = api.PatchMessage, m.Prefix.Version, max(m.Prefix.Index, 1)
		if m.Prefix.Index == 0 && m.Prefix.Total > 0 {
			ref.Kind, ref.Index = api.Cover, 0
		}
		addToSeries(t, m, hash, received)
	} else if event == api.Opened {
		ref.Kind = api.Opening
	}
	t.Messages = append(t.Messages, *ref)
	if !auto {
		t.Updated = received
		t.Unread = t.Unread || !ref.Admin
	}
	t.refresh()
	// Who writes to it is mailed what comes to it; not whom they copy, who
	// had it from them, and have the rest by writing to it too.
	if ref.Verified && ref.Hidden == "" && !auto {
		t.subscribe(m.From.Addr)
	}
	return event
}

// event is the feed's event of what happened to t.
func (d *Daemon) event(tx *bolt.Tx, repo string, t *threadRec, name string) (*api.Event, error) {
	c, err := recount(tx, repo)
	if err != nil {
		return nil, err
	}
	return &api.Event{Repo: repo, Num: t.Num, Kind: t.Kind, Event: name, Counts: c}, nil
}

// newThread is a thread m opens, a patch's if patch: the repository's next
// number.
func newThread(repo *repoRec, m *message.Message, ref msgRef, verified, patch bool) *threadRec {
	repo.Next++
	kind := api.Issue
	if patch {
		kind = api.Patch
	}
	title := m.Title
	if title == "" {
		title = "(no subject)"
	}
	return &threadRec{
		Summary: api.Summary{
			Num: repo.Next, Kind: kind, Title: title, Author: m.From, Opened: ref.Received, Updated: ref.Received,
			State: api.Open, Hidden: ref.Hidden, Verified: verified,
		},
		Root: ref.MessageID,
	}
}

// sameSeries is the open patch thread of m's title and sender, nil if
// there is none.
func sameSeries(tx *bolt.Tx, repo string, m *message.Message) (*threadRec, error) {
	num := 0
	err := forSummaries(tx, repo, 0, func(s api.Summary) error {
		if s.Kind == api.Patch && s.State == api.Open && strings.EqualFold(s.Title, m.Title) &&
			strings.EqualFold(s.Author.Addr, m.From.Addr) {
			num = s.Num
			return errFound
		}
		return nil
	})
	if num == 0 {
		return nil, err
	}
	t, _, err := getThread(tx, repo, num)
	return t, err
}

// errFound stops a walk of a repository's threads, at the one looked for.
var errFound = errors.New("found")

// revises reports whether m may change t's series: it is the admin's, or
// its author's, as sure that it is theirs as the thread's first message
// was. A message of the author's address that is not verified, where the
// first was, may be anyone's.
func revises(t *threadRec, m *message.Message, admin, verified bool) bool {
	return admin || (strings.EqualFold(m.From.Addr, t.Author.Addr) && (verified || !t.Verified))
}

// addVersion adds m's version to t, if t has not got it, and reports
// whether it did.
func addVersion(t *threadRec, m *message.Message, received time.Time) bool {
	if slices.ContainsFunc(t.Series, func(v versionRec) bool { return v.N == m.Prefix.Version }) {
		return false
	}
	t.Series = append(t.Series, versionRec{Version: api.Version{N: m.Prefix.Version, Received: received}})
	slices.SortFunc(t.Series, func(a, b versionRec) int { return a.N - b.N })
	return true
}

// addToSeries adds the patch or cover letter m, kept as hash, to its
// version of t's series.
func addToSeries(t *threadRec, m *message.Message, hash string, received time.Time) {
	addVersion(t, m, received)
	i := slices.IndexFunc(t.Series, func(v versionRec) bool { return v.N == m.Prefix.Version })
	v := &t.Series[i]
	v.Total = max(v.Total, m.Prefix.Total, 1)
	for _, tag := range m.Prefix.Tags {
		if !slices.Contains(v.Tags, tag) {
			v.Tags = append(v.Tags, tag)
		}
	}
	if m.Patch.Base != "" && v.Base == "" {
		v.Base = m.Patch.Base
	}
	if m.Prefix.Index == 0 && m.Prefix.Total > 0 {
		v.Cover = hash
	} else {
		idx := max(m.Prefix.Index, 1)
		for len(v.Patches) < max(idx, v.Total) {
			v.Patches = append(v.Patches, "")
		}
		if v.Patches[idx-1] == "" {
			v.Patches[idx-1] = hash
		}
	}
	v.Have = 0
	for _, p := range v.Patches {
		if p != "" {
			v.Have++
		}
	}
}

// refresh sets t's counts from its messages and series.
func (t *threadRec) refresh() {
	t.Comments = 0
	for _, m := range t.Messages {
		if m.Kind == api.Comment {
			t.Comments++
		}
	}
	t.Versions, t.Patches = len(t.Series), 0
	if n := len(t.Series); n > 0 {
		t.Patches = t.Series[n-1].Total
	}
}

// subscribe has addr mailed what comes to t.
func (t *threadRec) subscribe(addr string) {
	addr = strings.ToLower(addr)
	if addr != "" && !slices.Contains(t.Subscribers, addr) {
		t.Subscribers = append(t.Subscribers, addr)
	}
}

// unsubscribe has the address r's token was mailed to mailed no more of
// r's thread; or, without a token of a subscriber's, the sender of m, of
// r's thread or of any of its repository's, if a says it is who it says.
// An unverified request is let be: it may be anyone's, and is not
// answered, as the address it says it is from may not have sent it.
func (d *Daemon) unsubscribe(tx *bolt.Tx, r rcpt, m *message.Message, a auth) error {
	if r.Token != "" {
		t, ok, err := getThread(tx, r.Repo, r.Num)
		if err != nil || !ok {
			return err
		}
		for i, s := range t.Subscribers {
			if hmac.Equal([]byte(d.unsubToken(r.Repo, r.Num, s)), []byte(r.Token)) {
				t.Subscribers = slices.Delete(t.Subscribers, i, i+1)
				return putThread(tx, r.Repo, t)
			}
		}
	}
	if !a.Verified {
		d.log.Info("Ignored a request to unsubscribe that could not be verified", "from", m.From.Addr, "to", r.Addr)
		return nil
	}
	addr := strings.ToLower(m.From.Addr)
	drop := func(t *threadRec) error {
		if i := slices.Index(t.Subscribers, addr); i >= 0 {
			t.Subscribers = slices.Delete(t.Subscribers, i, i+1)
			return putThread(tx, r.Repo, t)
		}
		return nil
	}
	if r.Num != 0 {
		t, ok, err := getThread(tx, r.Repo, r.Num)
		if err != nil || !ok {
			return err
		}
		return drop(t)
	}
	var all []*threadRec
	if err := forThreads(tx, r.Repo, func(t *threadRec) error { all = append(all, t); return nil }); err != nil {
		return err
	}
	for _, t := range all {
		if err := drop(t); err != nil {
			return err
		}
	}
	return nil
}
