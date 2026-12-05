// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/tls"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net"
	"net/http"
	"os"
	"os/exec"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/emersion/go-sasl"
	"github.com/emersion/go-smtp"
	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/message"
)

// The outbox is what is to be sent: a letter to write, a mail to one
// address, or an event to a hook. What fails is tried again, a minute
// later, then longer each time up to an hour, for jobGiveUp; a mail the
// server refuses its recipient, for good, is not (see refused).
const (
	jobGiveUp   = 48 * time.Hour
	jobTimeout  = time.Minute
	hookTimeout = 10 * time.Second
	tokenKeep   = 14 * 24 * time.Hour // how long a bounce is told to its mail
)

// job is a letter to write, a mail to send, or an event to tell a hook.
type job struct {
	ID uint64 `json:"id"`
	// A letter: written, it is a mail to each of its addresses.
	Letter *letter `json:"letter,omitempty"`
	// A mail: the hash it is kept under in sent, its address, and the
	// address that unsubscribes it, if it is a thread's.
	File  string `json:"file,omitempty"`
	To    string `json:"to,omitempty"`
	Unsub string `json:"unsub,omitempty"`
	// An event: the hook's index in the configuration, the key events
	// merge by, and the event.
	Hook  int        `json:"hook,omitempty"`
	Key   string     `json:"key,omitempty"`
	Event *HookEvent `json:"event,omitempty"`

	Created time.Time `json:"created"`
	Due     time.Time `json:"due"`
	Tries   int       `json:"tries,omitempty"`
	Err     string    `json:"err,omitempty"`
}

// HookEvent is what a webhook is posted, and a command given on its
// standard input, as JSON.
type HookEvent struct {
	Event     string   `json:"event"` // opened, commented, revised
	Repo      string   `json:"repo"`
	Num       int      `json:"num"`
	Kind      api.Kind `json:"kind"`
	Title     string   `json:"title"`
	From      string   `json:"from"`
	Verified  bool     `json:"verified"`
	Version   int      `json:"version,omitempty"`
	Patches   int      `json:"patches,omitempty"`
	Excerpt   string   `json:"excerpt,omitempty"`
	MessageID string   `json:"message_id,omitempty"`
	// Count is how many messages it is of, merged.
	Count int       `json:"count"`
	At    time.Time `json:"at"`
}

// tell mails what came, ref, to thread t, and tells the hooks of it, as
// the event hookEvent.
func (d *Daemon) tell(tx *bolt.Tx, id string, repo *repoRec, t *threadRec, ref msgRef, m *message.Message, hookEvent string, verified bool, now time.Time) error {
	if d.conf.Send != nil {
		if err := d.mailOut(tx, id, repo, t, ref, verified, hookEvent, now); err != nil {
			return err
		}
	}
	excerpt := []rune(strings.TrimSpace(m.Text))
	if len(excerpt) > 200 {
		excerpt = append(excerpt[:200], '…')
	}
	ev := HookEvent{
		Event: hookEvent, Repo: repo.Name, Num: t.Num, Kind: t.Kind, Title: t.Title, From: m.From.Addr,
		Verified: verified, Excerpt: string(excerpt), MessageID: m.MessageID, Count: 1, At: now,
	}
	if (ref.Kind == api.PatchMessage || ref.Kind == api.Cover) && len(t.Series) > 0 {
		v := t.Series[len(t.Series)-1]
		ev.Version, ev.Patches = v.N, v.Total
	}
	// A series is told of once its patches have come, or after a while;
	// comments, a while after the first, all at once.
	due := now
	complete := true
	if i := slices.IndexFunc(t.Series, func(v versionRec) bool { return v.N == ref.Version }); i >= 0 {
		complete = t.Series[i].Have >= t.Series[i].Total
	}
	switch {
	case hookEvent == api.Commented:
		due = now.Add(commentWait)
	case !complete:
		due = now.Add(seriesWait)
	}
	for i, n := range d.conf.Notify {
		if n.Mail != "" || !n.wants(hookEvent, t.Kind, repo.Name) {
			continue
		}
		key := fmt.Sprintf("%d/%s/%d/%s/%d", i, repo.Name, t.Num, hookEvent, ev.Version)
		if err := d.coalesce(tx, job{Hook: i, Key: key, Event: &ev, Created: now, Due: due}, complete); err != nil {
			return err
		}
	}
	return nil
}

// mailOut mails ref on: to the thread's subscribers, if its sender is
// verified, and to the hooks that are addresses, whoever sent it; and the
// sender of a new thread its number.
func (d *Daemon) mailOut(tx *bolt.Tx, id string, repo *repoRec, t *threadRec, ref msgRef, verified bool, hookEvent string, now time.Time) error {
	sender := strings.ToLower(ref.From.Addr)
	var to []string
	if verified {
		for _, s := range t.Subscribers {
			if s != sender {
				to = append(to, s)
			}
		}
	}
	for _, n := range d.conf.Notify {
		if n.Mail != "" && n.wants(hookEvent, t.Kind, repo.Name) && !slices.Contains(to, strings.ToLower(n.Mail)) &&
			strings.ToLower(n.Mail) != sender {
			to = append(to, strings.ToLower(n.Mail))
		}
	}
	if len(to) > 0 {
		l := letterOf(id, repo.Name, t, to)
		l.Hash, l.From, l.Verified = ref.Hash, ref.From, verified
		if err := d.queueLetter(tx, l, now); err != nil {
			return err
		}
	}
	if verified && len(t.Messages) == 1 {
		l := letterOf(id, repo.Name, t, []string{sender})
		l.Text, l.Addr = d.opened(id, repo.Name, t, sender), sender
		return d.queueLetter(tx, l, now)
	}
	return nil
}

// queueLetter queues the letter l, to be written.
func (d *Daemon) queueLetter(tx *bolt.Tx, l letter, now time.Time) error {
	return d.enqueue(tx, job{Letter: &l, Created: now, Due: now})
}

// queueMail queues the mail hash, kept in sent, the letter l written, to
// each of its addresses that may be mailed: not one that bounces, nor one
// blocked as a spammer's.
func (d *Daemon) queueMail(tx *bolt.Tx, hash string, l letter, now time.Time) error {
	for _, addr := range l.To {
		s, err := getSender(tx, addr)
		if err != nil {
			return err
		}
		if s.Bounces >= maxBounces || s.Blocked || message.Domain(addr) == d.conf.Domain {
			continue
		}
		j := job{File: hash, To: addr, Unsub: d.unsubAddr(l.RepoID, l.Repo, l.Num, addr), Created: now, Due: now}
		if err := d.enqueue(tx, j); err != nil {
			return err
		}
	}
	return nil
}

func (d *Daemon) enqueue(tx *bolt.Tx, j job) error {
	id, err := tx.Bucket(bucketOutbox).NextSequence()
	if err != nil {
		return err
	}
	j.ID = id
	return putJob(tx, j, nil)
}

// The outbox's jobs are kept by ID, and indexed: by when they are due
// (bucketDue), and a hook's event not yet tried by the key events merge by
// (bucketHookKeys), which a job leaves as it is tried.

// dueKey is j's key in the due index: when it is due, then its ID.
func dueKey(j job) []byte {
	k := make([]byte, 16)
	binary.BigEndian.PutUint64(k, uint64(max(j.Due.UnixNano(), 0)))
	binary.BigEndian.PutUint64(k[8:], j.ID)
	return k
}

// putJob keeps j, and indexes it; was, if not nil, is j as it was kept.
func putJob(tx *bolt.Tx, j job, was *job) error {
	due := tx.Bucket(bucketDue)
	if was != nil {
		if err := due.Delete(dueKey(*was)); err != nil {
			return err
		}
	}
	if err := putJSON(tx.Bucket(bucketOutbox), idKey(j.ID), j); err != nil {
		return err
	}
	if err := due.Put(dueKey(j), nil); err != nil {
		return err
	}
	if j.Key != "" && j.Tries == 0 {
		return tx.Bucket(bucketHookKeys).Put([]byte(j.Key), idKey(j.ID))
	}
	return unhook(tx, j)
}

// dropJob forgets j.
func dropJob(tx *bolt.Tx, j job) error {
	return errors.Join(tx.Bucket(bucketOutbox).Delete(idKey(j.ID)), tx.Bucket(bucketDue).Delete(dueKey(j)), unhook(tx, j))
}

// unhook takes j out of the index of events to merge into, if it is in.
func unhook(tx *bolt.Tx, j job) error {
	b := tx.Bucket(bucketHookKeys)
	if j.Key == "" || !bytes.Equal(b.Get([]byte(j.Key)), idKey(j.ID)) {
		return nil
	}
	return b.Delete([]byte(j.Key))
}

// indexJobs indexes the outbox afresh: for a store kept before it was.
func indexJobs(tx *bolt.Tx) error {
	for _, name := range [][]byte{bucketDue, bucketHookKeys} {
		if tx.Bucket(name) != nil {
			if err := tx.DeleteBucket(name); err != nil {
				return err
			}
		}
		if _, err := tx.CreateBucket(name); err != nil {
			return err
		}
	}
	return tx.Bucket(bucketOutbox).ForEach(func(_, v []byte) error {
		var j job
		if err := json.Unmarshal(v, &j); err != nil {
			return err
		}
		return putJob(tx, j, nil)
	})
}

// coalesce queues j, a hook's event, or merges it into the one queued of
// its key and not yet tried: the latest event, counted, due when that one
// is, or now if complete says it is whole.
func (d *Daemon) coalesce(tx *bolt.Tx, j job, complete bool) error {
	var found job
	ok := false
	if id := tx.Bucket(bucketHookKeys).Get([]byte(j.Key)); id != nil {
		var err error
		if ok, err = getJSON(tx.Bucket(bucketOutbox), id, &found); err != nil {
			return err
		}
	}
	if !ok || found.Tries != 0 {
		return d.enqueue(tx, j)
	}
	was := found
	count := found.Event.Count + 1
	found.Event = j.Event
	found.Event.Count = count
	if complete && j.Due.Before(found.Due) {
		found.Due = j.Due
	}
	return putJob(tx, found, &was)
}

// wakeOutbox has the outbox looked at now.
func (d *Daemon) wakeOutbox() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}

// runOutbox sends what is due, until ctx is done, and then waits for the
// jobs under way.
func (d *Daemon) runOutbox(ctx context.Context) {
	defer d.outbox.jobs.Wait()
	for {
		next := d.sendDue(ctx)
		wait := time.Minute
		if !next.IsZero() {
			wait = min(max(next.Sub(d.now()), 50*time.Millisecond), time.Minute)
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return
		case <-d.wake:
		case <-t.C:
		}
		t.Stop()
	}
}

// outboxWorkers is how many jobs are done at once: a smarthost or a hook
// slow to answer holds up only the jobs for it.
const outboxWorkers = 8

// outboxRun is the jobs being done, by where they go (see job.dest): one
// at a time to each, in turn.
type outboxRun struct {
	mu    sync.Mutex
	dests map[string]bool
	jobs  sync.WaitGroup
}

// dest is where j goes: its address, or its hook. Jobs to one are done one
// at a time, as they were queued.
func (j job) dest() string {
	switch {
	case j.File != "":
		return "mail " + j.To
	case j.Letter != nil:
		return "letter " + strconv.FormatUint(j.ID, 10)
	default:
		return "hook " + strconv.Itoa(j.Hook)
	}
}

// sendDue starts the jobs due, as many at once as outboxWorkers, but one at
// a time to each place, and returns when the next is, zero if there is
// none. It does not wait for them: each wakes the outbox as it is done
// (see runOutbox).
func (d *Daemon) sendDue(ctx context.Context) time.Time {
	d.outbox.mu.Lock()
	busy := make(map[string]bool, len(d.outbox.dests))
	maps.Copy(busy, d.outbox.dests)
	d.outbox.mu.Unlock()
	var due []job
	var next time.Time
	now := d.now()
	err := d.store.db.View(func(tx *bolt.Tx) error {
		jobs := tx.Bucket(bucketOutbox)
		c := tx.Bucket(bucketDue).Cursor()
		for k, _ := c.First(); k != nil; k, _ = c.Next() {
			at := time.Unix(0, int64(binary.BigEndian.Uint64(k))) //nolint:gosec // written from a time
			if at.After(now) {
				next = at
				break
			}
			var j job
			if ok, err := getJSON(jobs, k[8:], &j); err != nil {
				return err
			} else if ok && !busy[j.dest()] {
				// Those after it to the same place wait their turn.
				busy[j.dest()] = true
				due = append(due, j)
			}
		}
		return nil
	})
	if err != nil {
		d.log.Error("Could not read the outbox", "error", err)
		return now.Add(time.Minute)
	}
	for _, j := range due {
		if ctx.Err() != nil {
			return time.Time{}
		}
		d.outbox.mu.Lock()
		if len(d.outbox.dests) >= outboxWorkers {
			d.outbox.mu.Unlock()
			break // the rest as one is done
		}
		if d.outbox.dests == nil {
			d.outbox.dests = map[string]bool{}
		}
		d.outbox.dests[j.dest()] = true
		d.outbox.mu.Unlock()
		d.outbox.jobs.Go(func() {
			defer func() {
				d.outbox.mu.Lock()
				delete(d.outbox.dests, j.dest())
				d.outbox.mu.Unlock()
				d.wakeOutbox() // what it queued, and what waited for it
			}()
			d.run(ctx, j)
		})
	}
	return next
}

// permanent is a failure trying again would not mend.
type permanent struct{ error }

func (p permanent) Unwrap() error { return p.error }

// refused is the server refusing for good to take a mail for its
// recipient (RCPT), or the mail itself (DATA): as a bounce would say, it
// is counted against the address. What it refuses before, the server's
// own, or the sender's, is not.
type refused struct{ error }

func (r refused) Unwrap() error { return r.error }

// run does the job j, and drops it, or has it tried again.
func (d *Daemon) run(ctx context.Context, j job) {
	ctx, cancel := context.WithTimeout(ctx, jobTimeout)
	defer cancel()
	var err error
	var written string // the letter j, written
	switch {
	case j.Letter != nil:
		written, err = d.write(*j.Letter)
	case j.File != "":
		err = d.sendMail(ctx, j)
	default:
		// Told as it is now, what was merged into it since it was read
		// with it; events that come while it is told are merged into
		// another.
		gone := false
		err = d.store.db.Update(func(tx *bolt.Tx) error {
			ok, err := getJSON(tx.Bucket(bucketOutbox), idKey(j.ID), &j)
			if gone = !ok; err != nil || gone {
				return err
			}
			return unhook(tx, j)
		})
		if gone {
			return
		}
		if err == nil {
			err = d.runHook(ctx, j)
		}
	}
	if ctx.Err() != nil && err != nil && errors.Is(err, context.Canceled) {
		return // stopping: done as the daemon starts again
	}
	log := d.log.With("job", j.ID, "to", j.To, "hook", j.Key)
	var perm permanent
	var ref refused
	gaveUp := err != nil && (errors.As(err, &perm) || d.now().Sub(j.Created) > jobGiveUp)
	bounced := j.File != "" && errors.As(err, &ref)
	err2 := d.store.db.Update(func(tx *bolt.Tx) error {
		if err == nil || gaveUp {
			if bounced {
				if err := d.countBounce(tx, j.To); err != nil {
					return err
				}
			}
			if err == nil && j.Letter != nil {
				if err := d.queueMail(tx, written, *j.Letter, d.now()); err != nil {
					return err
				}
			}
			return dropJob(tx, j)
		}
		was := j
		j.Tries++
		j.Err = err.Error()
		j.Due = d.now().Add(min(time.Minute<<min(j.Tries-1, 10), time.Hour))
		return putJob(tx, j, &was)
	})
	switch {
	case err2 != nil:
		log.Error("Could not record a job", "error", err2)
	case gaveUp:
		log.Warn("Gave up", "error", err)
	case err != nil:
		log.Warn("Failed: tried again", "error", err, "tries", j.Tries+1)
	}
}

// sendMail sends the mail j, from a token that tells its bounce.
func (d *Daemon) sendMail(ctx context.Context, j job) error {
	raw, err := d.store.read("sent", j.File)
	if err != nil {
		return permanent{err}
	}
	var b [12]byte
	_, _ = rand.Read(b[:])
	token := hex.EncodeToString(b[:])
	err = d.store.db.Update(func(tx *bolt.Tx) error {
		return putJSON(tx.Bucket(bucketTokens), []byte(token), tokenRec{Addr: j.To, Sent: d.now()})
	})
	if err != nil {
		return err
	}
	if j.Unsub != "" {
		// Its own, outside what is signed (see sign).
		raw = append([]byte("List-Unsubscribe: <mailto:"+j.Unsub+">\r\n"), raw...)
	}
	err = d.send(ctx, "bounces+"+token+"@"+d.conf.Domain, j.To, raw)
	var ref refused
	if errors.As(err, &ref) {
		return permanent{err}
	}
	return err
}

// tokenRec is the address a token's mail was sent to.
type tokenRec struct {
	Addr string    `json:"addr"`
	Sent time.Time `json:"sent"`
}

// bounced counts the bounce m of the mail token was of against its
// address.
func (d *Daemon) bounced(token string, m *message.Message) {
	err := d.store.db.Update(func(tx *bolt.Tx) error {
		var t tokenRec
		ok, err := getJSON(tx.Bucket(bucketTokens), []byte(token), &t)
		if err != nil || !ok {
			return err
		}
		d.log.Info("A mail bounced", "to", t.Addr, "subject", m.Subject)
		if err := tx.Bucket(bucketTokens).Delete([]byte(token)); err != nil {
			return err
		}
		return d.countBounce(tx, t.Addr)
	})
	if err != nil {
		d.log.Error("Could not record a bounce", "error", err)
	}
}

func (d *Daemon) countBounce(tx *bolt.Tx, addr string) error {
	s, err := getSender(tx, addr)
	if err != nil {
		return err
	}
	s.Bounces++
	return putSender(tx, addr, s)
}

// pruneTokens forgets the tokens of mails sent longer ago than tokenKeep.
func (d *Daemon) pruneTokens() error {
	cutoff := d.now().Add(-tokenKeep)
	return d.store.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketTokens)
		var old [][]byte
		err := b.ForEach(func(k, v []byte) error {
			var t tokenRec
			if json.Unmarshal(v, &t) != nil || t.Sent.Before(cutoff) {
				old = append(old, slices.Clone(k))
			}
			return nil
		})
		for _, k := range old {
			err = errors.Join(err, b.Delete(k))
		}
		return err
	})
}

// runHook tells the hook of j its event.
func (d *Daemon) runHook(ctx context.Context, j job) error {
	if j.Hook < 0 || j.Hook >= len(d.conf.Notify) || j.Event == nil {
		return permanent{errors.New("no such hook: the configuration changed")}
	}
	n := d.conf.Notify[j.Hook]
	body, err := json.Marshal(j.Event)
	if err != nil {
		return permanent{err}
	}
	ctx, cancel := context.WithTimeout(ctx, hookTimeout)
	defer cancel()
	if n.Webhook != "" {
		req, err := http.NewRequestWithContext(ctx, http.MethodPost, n.Webhook, bytes.NewReader(body))
		if err != nil {
			return permanent{err}
		}
		req.Header.Set("Content-Type", "application/json")
		req.Header.Set("User-Agent", "sshtash-mail")
		resp, err := d.http.Do(req)
		if err != nil {
			return err
		}
		_ = resp.Body.Close()
		if resp.StatusCode < 200 || resp.StatusCode > 299 {
			return fmt.Errorf("the webhook answered %s", resp.Status)
		}
		return nil
	}
	cmd := exec.CommandContext(ctx, n.Exec[0], n.Exec[1:]...) //nolint:gosec // the admin's own command
	cmd.Stdin = bytes.NewReader(body)
	cmd.Env = append(os.Environ(), "SSHTASH_EVENT="+j.Event.Event, "SSHTASH_REPO="+j.Event.Repo,
		fmt.Sprintf("SSHTASH_NUM=%d", j.Event.Num))
	if out, err := cmd.CombinedOutput(); err != nil {
		return fmt.Errorf("%s: %w: %s", n.Exec[0], err, strings.TrimSpace(string(out)))
	}
	return nil
}

// smarthost sends raw to to, from from, through the server [send] says.
func (d *Daemon) smarthost(ctx context.Context, from, to string, raw []byte) error {
	s := d.conf.Send
	host, _, _ := net.SplitHostPort(s.Addr)
	var dialer net.Dialer
	conn, err := dialer.DialContext(ctx, "tcp", s.Addr)
	if err != nil {
		return err
	}
	if deadline, ok := ctx.Deadline(); ok {
		_ = conn.SetDeadline(deadline)
	}
	var c *smtp.Client
	switch s.TLS {
	case "tls":
		c = smtp.NewClient(tls.Client(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}))
	case "starttls":
		if c, err = smtp.NewClientStartTLS(conn, &tls.Config{ServerName: host, MinVersion: tls.VersionTLS12}); err != nil {
			_ = conn.Close()
			return err
		}
	default:
		c = smtp.NewClient(conn)
	}
	defer func() { _ = c.Close() }()
	if err := c.Hello(d.conf.Domain); err != nil {
		return err
	}
	if s.Username != "" {
		pw, err := os.ReadFile(string(s.PasswordFile))
		if err != nil {
			return err
		}
		if err := c.Auth(sasl.NewPlainClient("", s.Username, strings.TrimRight(string(pw), "\r\n"))); err != nil {
			return err
		}
	}
	if err := c.Mail(from, nil); err != nil {
		return err
	}
	if err := c.Rcpt(to, nil); err != nil {
		return refusal(err)
	}
	w, err := c.Data()
	if err != nil {
		return refusal(err)
	}
	if _, err := w.Write(raw); err != nil {
		_ = w.Close()
		return err
	}
	if err := w.Close(); err != nil {
		return refusal(err)
	}
	return c.Quit()
}

// refusal is err, the server's answer to a mail's recipient or data: one
// for good is refused.
func refusal(err error) error {
	var se *smtp.SMTPError
	if errors.As(err, &se) && se.Code >= 500 {
		return refused{err}
	}
	return err
}
