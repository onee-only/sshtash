// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"crypto/rand"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"time"

	bolt "go.etcd.io/bbolt"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// The store is a bbolt database beside the messages, each kept as it came
// in a file named by its hash (raw), and what was sent, the same (sent):
//
//	repos     repository ID → repoRec
//	names     a repository's name, lower-case → its IDs, of those not gone
//	threads   repository ID → (number → threadRec)
//	summaries repository ID → (number → its api.Summary), for lists
//	msgids    repository ID NUL Message-ID → thread number
//	senders   address → senderRec
//	outbox    job ID → job
//	due       when a job is due, its ID → nothing (see putJob)
//	hookkeys  the key a hook's events merge by → the job they merge into
//	tokens    VERP token → address mailed, for bounces
//	meta      "unsubscribe" → the key unsubscribe tokens are made with
var (
	bucketRepos    = []byte("repos")
	bucketNames    = []byte("names")
	bucketThreads  = []byte("threads")
	bucketSummary  = []byte("summaries")
	bucketMsgIDs   = []byte("msgids")
	bucketSenders  = []byte("senders")
	bucketOutbox   = []byte("outbox")
	bucketDue      = []byte("due")
	bucketHookKeys = []byte("hookkeys")
	bucketTokens   = []byte("tokens")
	bucketMeta     = []byte("meta")
)

// unsubscribeKey is the meta key of the key unsubscribe tokens are made
// with (see unsubToken).
var unsubscribeKey = []byte("unsubscribe")

type store struct {
	db  *bolt.DB
	dir string // the data directory
	// secret is what unsubscribe tokens are made with: made at random as
	// the store is, and kept, so that a token mailed stays good.
	secret []byte
}

// repoRec is a repository, as sshtash last said; Gone once it said no more
// of it. Next is its next thread's number, and Counts its counts as its
// threads last changed, nil if they are not known.
type repoRec struct {
	Name   string `json:"name"`
	Public bool   `json:"public"`
	Gone   bool   `json:"gone,omitempty"`
	// Accepts is what it takes by mail; "" for nothing new.
	Accepts api.Accepts `json:"accepts,omitempty"`
	Next    int         `json:"next"`
	Counts  *api.Counts `json:"counts,omitempty"`
}

// threadRec is a thread.
type threadRec struct {
	api.Summary
	// Root is the Message-ID of its first message.
	Root     string       `json:"root"`
	Messages []msgRef     `json:"messages"`
	Series   []versionRec `json:"series,omitempty"`
	// Subscribers are mailed what comes to it.
	Subscribers []string `json:"subscribers,omitempty"`
}

// msgRef is a message of a thread.
type msgRef struct {
	Hash      string          `json:"hash"`
	MessageID string          `json:"message_id"`
	Kind      api.MessageKind `json:"kind"`
	From      api.Person      `json:"from"`
	Date      time.Time       `json:"date"`
	Received  time.Time       `json:"received"`
	Subject   string          `json:"subject"`
	Verified  bool            `json:"verified"`
	Admin     bool            `json:"admin,omitempty"`
	Hidden    api.Hidden      `json:"hidden,omitempty"`
	Version   int             `json:"version,omitempty"`
	Index     int             `json:"index,omitempty"`
	// Digest is the SHA-256 of the message as it came, without what the
	// daemon put over it: another with its Message-ID and this is it,
	// sent again. "" for one kept before it was kept.
	Digest string `json:"digest,omitempty"`
}

// versionRec is a version of a series: its cover letter's hash, and its
// patches', by index (from 1, "" for one that has not come).
type versionRec struct {
	api.Version
	Cover   string   `json:"cover,omitempty"`
	Patches []string `json:"patches"`
}

// senderRec is what is known of an address.
type senderRec struct {
	// Blocked: what it mails is hidden as spam.
	Blocked bool `json:"blocked,omitempty"`
	// Bounces is how many of the mails to it bounced in a row; past
	// maxBounces it is mailed no more.
	Bounces int `json:"bounces,omitempty"`
}

// maxBounces is how many bounces in a row stop an address being mailed.
const maxBounces = 3

func openStore(dir string) (*store, error) {
	for _, sub := range []string{"raw", "sent"} {
		if err := os.MkdirAll(filepath.Join(dir, sub), 0o700); err != nil {
			return nil, err
		}
	}
	db, err := bolt.Open(filepath.Join(dir, "mail.db"), 0o600, &bolt.Options{Timeout: time.Second})
	var secret []byte
	if err != nil {
		return nil, fmt.Errorf("%s: %w (is another sshtash-mail running?)", dir, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		// The indexes, kept since the store was first made: made afresh
		// for one kept before them.
		fresh := tx.Bucket(bucketRepos) == nil
		unindexed := !fresh && tx.Bucket(bucketNames) == nil
		unsummed := !fresh && tx.Bucket(bucketSummary) == nil
		for _, b := range [][]byte{bucketRepos, bucketNames, bucketThreads, bucketSummary, bucketMsgIDs, bucketSenders,
			bucketOutbox, bucketDue, bucketHookKeys, bucketTokens, bucketMeta} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		meta := tx.Bucket(bucketMeta)
		if secret = slices.Clone(meta.Get(unsubscribeKey)); secret == nil {
			secret = make([]byte, 32)
			_, _ = rand.Read(secret)
			if err := meta.Put(unsubscribeKey, secret); err != nil {
				return err
			}
		}
		if unindexed {
			if err := errors.Join(indexNames(tx), indexJobs(tx)); err != nil {
				return err
			}
		}
		if unsummed {
			return summarize(tx)
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{db: db, dir: dir, secret: secret}, nil
}

func (s *store) close() error { return s.db.Close() }

// keep writes raw, a message, to a file named by its hash, unless it is
// there already, and returns the hash.
func (s *store) keep(sub string, raw []byte) (string, error) {
	sum := sha256.Sum256(raw)
	hash := hex.EncodeToString(sum[:])
	path := s.path(sub, hash)
	if _, err := os.Stat(path); err == nil {
		return hash, nil
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return "", err
	}
	tmp, err := os.CreateTemp(filepath.Dir(path), ".tmp-*")
	if err != nil {
		return "", err
	}
	_, err = tmp.Write(raw)
	if err == nil {
		err = tmp.Sync()
	}
	err = errors.Join(err, tmp.Close())
	if err == nil {
		err = os.Rename(tmp.Name(), path)
	}
	if err != nil {
		_ = os.Remove(tmp.Name())
		return "", err
	}
	return hash, nil
}

// path is where the message hash is kept.
func (s *store) path(sub, hash string) string {
	if len(hash) < 3 || strings.ContainsAny(hash, `/\.`) {
		hash = "invalid"
	}
	return filepath.Join(s.dir, sub, hash[:2], hash+".eml")
}

// read is the message hash, as it came.
func (s *store) read(sub, hash string) ([]byte, error) { return os.ReadFile(s.path(sub, hash)) }

func numKey(n int) []byte { return fmt.Appendf(nil, "%010d", n) }

func idKey(n uint64) []byte { return binary.BigEndian.AppendUint64(nil, n) }

func getJSON(b *bolt.Bucket, key []byte, v any) (bool, error) {
	raw := b.Get(key)
	if raw == nil {
		return false, nil
	}
	return true, json.Unmarshal(raw, v)
}

func putJSON(b *bolt.Bucket, key []byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put(key, raw)
}

// repo is the repository id.
func getRepo(tx *bolt.Tx, id string) (repoRec, bool, error) {
	var r repoRec
	ok, err := getJSON(tx.Bucket(bucketRepos), []byte(id), &r)
	return r, ok, err
}

// repoByName is the repository named name, as it is or else as it is in
// another case, if one alone is: a mail's address is not case-sensitive.
func repoByName(tx *bolt.Tx, name string) (string, repoRec, bool, error) {
	var ids []string
	if _, err := getJSON(tx.Bucket(bucketNames), []byte(pluginapi.FoldName(name)), &ids); err != nil {
		return "", repoRec{}, false, err
	}
	var found []repoRec
	for _, id := range ids {
		r, ok, err := getRepo(tx, id)
		if err != nil {
			return "", repoRec{}, false, err
		}
		if ok && r.Name == name {
			return id, r, true, nil
		}
		found = append(found, r)
	}
	if len(ids) == 1 && len(found) == 1 {
		return ids[0], found[0], true, nil
	}
	return "", repoRec{}, false, nil
}

// indexNames indexes the repositories not gone by their names afresh.
func indexNames(tx *bolt.Tx) error {
	if tx.Bucket(bucketNames) != nil {
		if err := tx.DeleteBucket(bucketNames); err != nil {
			return err
		}
	}
	names, err := tx.CreateBucket(bucketNames)
	if err != nil {
		return err
	}
	byName := map[string][]string{}
	err = tx.Bucket(bucketRepos).ForEach(func(k, v []byte) error {
		var r repoRec
		if err := json.Unmarshal(v, &r); err != nil {
			return err
		}
		if !r.Gone {
			name := pluginapi.FoldName(r.Name)
			byName[name] = append(byName[name], string(k))
		}
		return nil
	})
	for name, ids := range byName {
		err = errors.Join(err, putJSON(names, []byte(name), ids))
	}
	return err
}

// threads is the repository id's bucket of threads.
func threads(tx *bolt.Tx, id string) (*bolt.Bucket, error) { return repoBucket(tx, bucketThreads, id) }

// summaries is the repository id's bucket of its threads' summaries.
func summaries(tx *bolt.Tx, id string) (*bolt.Bucket, error) {
	return repoBucket(tx, bucketSummary, id)
}

// repoBucket is the repository id's bucket in the bucket named name: made
// if tx writes, nil if it does not and there is none.
func repoBucket(tx *bolt.Tx, name []byte, id string) (*bolt.Bucket, error) {
	if tx.Writable() {
		return tx.Bucket(name).CreateBucketIfNotExists([]byte(id))
	}
	return tx.Bucket(name).Bucket([]byte(id)), nil
}

// getThread is the thread num of the repository id.
func getThread(tx *bolt.Tx, id string, num int) (*threadRec, bool, error) {
	b, err := threads(tx, id)
	if err != nil || b == nil {
		return nil, false, err
	}
	var t threadRec
	ok, err := getJSON(b, numKey(num), &t)
	return &t, ok, err
}

func putThread(tx *bolt.Tx, id string, t *threadRec) error {
	b, err := threads(tx, id)
	if err != nil {
		return err
	}
	if err := putJSON(b, numKey(t.Num), t); err != nil {
		return err
	}
	if b, err = summaries(tx, id); err != nil {
		return err
	}
	return putJSON(b, numKey(t.Num), t.Summary)
}

// forThreads calls fn for each thread of the repository id, newest first.
func forThreads(tx *bolt.Tx, id string, fn func(t *threadRec) error) error {
	b, err := threads(tx, id)
	if err != nil || b == nil {
		return err
	}
	c := b.Cursor()
	for k, v := c.Last(); k != nil; k, v = c.Prev() {
		var t threadRec
		if err := json.Unmarshal(v, &t); err != nil {
			return err
		}
		if err := fn(&t); err != nil {
			return err
		}
	}
	return nil
}

// forSummaries calls fn for each thread's summary of the repository id,
// newest first: of those numbered below before, if it is not 0.
func forSummaries(tx *bolt.Tx, id string, before int, fn func(s api.Summary) error) error {
	b, err := summaries(tx, id)
	if err != nil || b == nil {
		return err
	}
	c := b.Cursor()
	var k, v []byte
	if before > 0 {
		k, _ = c.Seek(numKey(before))
	}
	if k == nil {
		k, v = c.Last()
	} else {
		k, v = c.Prev()
	}
	for ; k != nil; k, v = c.Prev() {
		var s api.Summary
		if err := json.Unmarshal(v, &s); err != nil {
			return err
		}
		if err := fn(s); err != nil {
			return err
		}
	}
	return nil
}

// summarize keeps every thread's summary afresh, for a store kept before
// they were.
func summarize(tx *bolt.Tx) error {
	return tx.Bucket(bucketThreads).ForEachBucket(func(id []byte) error {
		return forThreads(tx, string(id), func(t *threadRec) error {
			b, err := summaries(tx, string(id))
			if err != nil {
				return err
			}
			return putJSON(b, numKey(t.Num), t.Summary)
		})
	})
}

func msgIDKey(repo, id string) []byte { return []byte(repo + "\x00" + id) }

// threadOf is the thread of the repository repo that has a message of one
// of ids, the first it finds, 0 for none.
func threadOf(tx *bolt.Tx, repo string, ids ...string) int {
	b := tx.Bucket(bucketMsgIDs)
	for _, id := range slices.Backward(ids) { // the nearest first
		if id == "" {
			continue
		}
		if v := b.Get(msgIDKey(repo, id)); v != nil {
			var n int
			if _, err := fmt.Sscanf(string(v), "%d", &n); err == nil {
				return n
			}
		}
	}
	return 0
}

func getSender(tx *bolt.Tx, addr string) (senderRec, error) {
	var s senderRec
	_, err := getJSON(tx.Bucket(bucketSenders), []byte(strings.ToLower(addr)), &s)
	return s, err
}

func putSender(tx *bolt.Tx, addr string, s senderRec) error {
	b := tx.Bucket(bucketSenders)
	if s == (senderRec{}) {
		return b.Delete([]byte(strings.ToLower(addr)))
	}
	return putJSON(b, []byte(strings.ToLower(addr)), s)
}

// recount counts the repository id's threads, and keeps the counts with
// it: as its threads change.
func recount(tx *bolt.Tx, id string) (api.Counts, error) {
	c, err := counts(tx, id)
	if err != nil {
		return c, err
	}
	rec, ok, err := getRepo(tx, id)
	if err != nil || !ok {
		return c, err
	}
	rec.Counts = &c
	return c, putJSON(tx.Bucket(bucketRepos), []byte(id), rec)
}

// counts are the repository id's counts, counted.
func counts(tx *bolt.Tx, id string) (api.Counts, error) {
	var c api.Counts
	err := forSummaries(tx, id, 0, func(t api.Summary) error {
		if t.Unread {
			c.Unread++
		}
		if t.State != api.Open || t.Hidden != "" {
			return nil
		}
		if t.Kind == api.Patch {
			c.Patches++
		} else {
			c.Issues++
		}
		return nil
	})
	return c, err
}
