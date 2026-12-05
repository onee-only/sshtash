// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"net/http"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"time"
)

// Event is one of a Feed's: what the daemon published, and where it is in
// the feed.
type Event struct {
	Cursor string          `json:"cursor"`
	Data   json.RawMessage `json:"data"`
}

// Follow follows the feed at path (see Feed) from cursor ("" for its
// start), calling fn for each event, in order, until ctx is done; fn
// returns the cursor to go on from, the event's most often, which the
// plugin keeps (in its KV) to go on from after a restart. Follow asks
// again, waiting longer each time up to a minute, while the daemon is
// unavailable, and returns fn's error, or nil once ctx is done.
func (c *Client) Follow(ctx context.Context, path, cursor string, fn func(e Event) (string, error)) error {
	var backoff time.Duration
	for ctx.Err() == nil {
		events, ok := c.poll(ctx, path, cursor, &backoff)
		if !ok {
			continue
		}
		for _, e := range events {
			var err error
			if cursor, err = fn(e); err != nil {
				return err
			}
		}
	}
	return nil
}

// poll asks the feed at path for the events after cursor. If the daemon
// does not answer, it waits backoff, longer each time, and reports so.
func (c *Client) poll(ctx context.Context, path, cursor string, backoff *time.Duration) ([]Event, bool) {
	var events []Event
	q := url.Values{"after": {cursor}}
	// The feed waits up to feedWait for an event: a while longer for the
	// answer.
	if err := c.json(ctx, http.MethodGet, path+"?"+q.Encode(), nil, &events, feedWait+c.timeout); err != nil {
		*backoff = min(max(2**backoff, time.Second), time.Minute)
		select {
		case <-ctx.Done():
		case <-time.After(*backoff):
		}
		return nil, false
	}
	*backoff = 0
	return events, true
}

// feedWait is how long a Feed waits for an event before it answers none.
const feedWait = 30 * time.Second

// feedKeep is how many events a Feed keeps for a follower to catch up on.
const feedKeep = 1024

// feedPage is about how many bytes of events a Feed answers at once, but
// always one: well under the largest answer a Client reads by default,
// which every event kept, together, may not be.
const feedPage = 256 << 10

// MaxEvent is the largest event a Feed publishes, as JSON: one alone is an
// answer a Client reads by default.
const MaxEvent = 64 << 10

// ErrEventTooLarge is Publish's error for an event larger than MaxEvent.
var ErrEventTooLarge = errors.New("remote: event too large")

// Feed is a daemon's events, for sshtash to follow (Client.Follow): the
// last of them kept in memory, numbered. A follower further behind than
// the feed keeps is given what it keeps; one asking after the last waits
// for the next. A cursor is of one feed, of one run of the daemon: a
// follower with another's, of the daemon before it restarted, is given
// what this one keeps, from its start. Its zero value is not usable; build
// it with NewFeed.
type Feed struct {
	epoch  string // this feed's, in its cursors
	mu     sync.Mutex
	events []Event
	next   uint64        // the next event's number
	more   chan struct{} // closed when an event is published
}

// NewFeed is an empty feed.
func NewFeed() *Feed {
	var b [6]byte
	_, _ = rand.Read(b[:])
	return &Feed{epoch: hex.EncodeToString(b[:]), next: 1, more: make(chan struct{})}
}

// Publish adds data, as JSON, to the feed, and returns its cursor. Data
// larger than MaxEvent is ErrEventTooLarge.
func (f *Feed) Publish(data any) (string, error) {
	raw, err := json.Marshal(data)
	if err != nil {
		return "", err
	}
	if len(raw) > MaxEvent {
		return "", ErrEventTooLarge
	}
	f.mu.Lock()
	defer f.mu.Unlock()
	cursor := f.epoch + "." + strconv.FormatUint(f.next, 10)
	f.next++
	f.events = append(f.events, Event{Cursor: cursor, Data: raw})
	if len(f.events) > feedKeep {
		f.events = append(f.events[:0:0], f.events[len(f.events)-feedKeep:]...)
	}
	close(f.more)
	f.more = make(chan struct{})
	return cursor, nil
}

// after is the events after cursor, as many as make up a page (see
// feedPage), and the channel closed when another is published.
func (f *Feed) after(cursor uint64) ([]Event, <-chan struct{}) {
	f.mu.Lock()
	defer f.mu.Unlock()
	var out []Event
	size := 0
	for _, e := range f.events {
		if f.number(e.Cursor) <= cursor {
			continue
		}
		// Its JSON: {"cursor":"…","data":…}, and a comma.
		size += len(e.Cursor) + len(e.Data) + 22
		if len(out) > 0 && size > feedPage {
			break // the rest on the next page
		}
		out = append(out, e)
	}
	return out, f.more
}

// number is the number of the cursor, 0 (before the first) if it is not
// this feed's.
func (f *Feed) number(cursor string) uint64 {
	epoch, num, ok := strings.Cut(cursor, ".")
	if !ok || epoch != f.epoch {
		return 0
	}
	n, _ := strconv.ParseUint(num, 10, 64)
	return n
}

// Handler answers a follower, GET ?after=<cursor>: the events after it, a
// page of them, or, if there are none, the next, waiting up to feedWait
// for one. A cursor not
// of this feed (or "") is before its first event.
func (f *Feed) Handler() http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		cursor := f.number(r.URL.Query().Get("after"))
		ctx, cancel := context.WithTimeout(r.Context(), feedWait)
		defer cancel()
		events, more := f.after(cursor)
		if len(events) == 0 {
			select {
			case <-more:
				events, _ = f.after(cursor)
			case <-ctx.Done():
				if errors.Is(r.Context().Err(), context.Canceled) {
					return // the follower is gone
				}
			}
		}
		if events == nil {
			events = []Event{}
		}
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(events)
	})
}
