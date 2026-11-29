// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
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

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// The store is a bbolt database beside the messages, each kept as it came
// in a file named by its hash (raw), and what was sent, the same (sent):
//
//	repos     repository ID → repoRec
//	threads   repository ID → (number → threadRec)
//	msgids    repository ID NUL Message-ID → thread number
//	senders   address → senderRec
//	outbox    job ID → job
//	tokens    VERP token → address mailed, for bounces
var (
	bucketRepos   = []byte("repos")
	bucketThreads = []byte("threads")
	bucketMsgIDs  = []byte("msgids")
	bucketSenders = []byte("senders")
	bucketOutbox  = []byte("outbox")
	bucketTokens  = []byte("tokens")
)

type store struct {
	db  *bolt.DB
	dir string // the data directory
}

// repoRec is a repository, as sshtash last said; Gone once it said no more
// of it. Next is its next thread's number.
type repoRec struct {
	Name   string `json:"name"`
	Public bool   `json:"public"`
	Gone   bool   `json:"gone,omitempty"`
	Next   int    `json:"next"`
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
	if err != nil {
		return nil, fmt.Errorf("%s: %w (is another sshtash-mail running?)", dir, err)
	}
	err = db.Update(func(tx *bolt.Tx) error {
		for _, b := range [][]byte{bucketRepos, bucketThreads, bucketMsgIDs, bucketSenders, bucketOutbox, bucketTokens} {
			if _, err := tx.CreateBucketIfNotExists(b); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		_ = db.Close()
		return nil, err
	}
	return &store{db: db, dir: dir}, nil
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
	var folded []string
	var exact string
	recs := map[string]repoRec{}
	err := tx.Bucket(bucketRepos).ForEach(func(k, v []byte) error {
		var r repoRec
		if err := json.Unmarshal(v, &r); err != nil {
			return err
		}
		if r.Gone {
			return nil
		}
		id := string(k)
		recs[id] = r
		switch {
		case r.Name == name:
			exact = id
		case strings.EqualFold(r.Name, name):
			folded = append(folded, id)
		}
		return nil
	})
	switch {
	case err != nil:
		return "", repoRec{}, false, err
	case exact != "":
		return exact, recs[exact], true, nil
	case len(folded) == 1:
		return folded[0], recs[folded[0]], true, nil
	}
	return "", repoRec{}, false, nil
}

// threads is the repository id's bucket of threads.
func threads(tx *bolt.Tx, id string) (*bolt.Bucket, error) {
	if tx.Writable() {
		return tx.Bucket(bucketThreads).CreateBucketIfNotExists([]byte(id))
	}
	return tx.Bucket(bucketThreads).Bucket([]byte(id)), nil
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
	return putJSON(b, numKey(t.Num), t)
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

// counts are the repository id's counts.
func counts(tx *bolt.Tx, id string) (api.Counts, error) {
	var c api.Counts
	err := forThreads(tx, id, func(t *threadRec) error {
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
