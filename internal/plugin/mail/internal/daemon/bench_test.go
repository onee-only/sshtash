// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"net/http"
	"net/http/httptest"
	"strconv"
	"strings"
	"testing"
	"time"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// busy is a daemon whose public repository id-proj has 1,000 threads of
// 30 messages each.
func busy(b *testing.B) *Daemon {
	s, err := openStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.close() })
	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := putJSON(tx.Bucket(bucketRepos), []byte("id-proj"), repoRec{Name: "proj", Public: true}); err != nil {
			return err
		}
		when := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
		for n := 1; n <= 1000; n++ {
			t := &threadRec{Summary: api.Summary{Num: n, Kind: api.Issue, Title: "thread " + strconv.Itoa(n), State: api.Open}}
			for i := range 30 {
				id := strconv.Itoa(n) + "." + strconv.Itoa(i) + "@example.org"
				t.Messages = append(t.Messages, msgRef{Hash: id, MessageID: id, Subject: "Re: thread", Date: when, Received: when,
					From: api.Person{Name: "Alice", Addr: "alice@example.org"}})
			}
			if err := putThread(tx, "id-proj", t); err != nil {
				return err
			}
		}
		return nil
	})
	if err != nil {
		b.Fatal(err)
	}
	return &Daemon{store: s}
}

// BenchmarkThreads lists the first page of the open threads of a
// repository with 1,000, as a tab does.
func BenchmarkThreads(b *testing.B) {
	d := busy(b)
	for b.Loop() {
		rec := httptest.NewRecorder()
		d.getThreads(rec, httptest.NewRequest(http.MethodGet, api.PathThreads+"?repo=id-proj&kind=issue&state=open&limit=100", nil))
		if rec.Code != http.StatusOK {
			b.Fatal(rec.Code, rec.Body)
		}
	}
}

// BenchmarkCounts counts the threads of a repository with 1,000, as each
// mail filed does.
func BenchmarkCounts(b *testing.B) {
	d := busy(b)
	for b.Loop() {
		err := d.store.db.View(func(tx *bolt.Tx) error {
			_, err := counts(tx, "id-proj")
			return err
		})
		if err != nil {
			b.Fatal(err)
		}
	}
}

// BenchmarkThread reads a thread of 30 messages, each a reply quoting
// the last, as it is opened.
func BenchmarkThread(b *testing.B) {
	s, err := openStore(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	b.Cleanup(func() { _ = s.close() })
	when := time.Date(2026, 11, 2, 10, 0, 0, 0, time.UTC)
	t := &threadRec{Summary: api.Summary{Num: 1, Kind: api.Issue, Title: "thread", State: api.Open}}
	body := ""
	for i := range 30 {
		body = "Reply " + strconv.Itoa(i) + ", with some words of its own.\r\n\r\n" +
			strings.ReplaceAll("> "+body, "\r\n", "\r\n> ") + "\r\n"
		if len(body) > 4000 {
			body = body[:4000] + "\r\n"
		}
		raw := "From: Alice <alice@example.org>\r\nTo: proj@forge.example\r\nSubject: Re: thread\r\n" +
			"Date: Mon, 2 Nov 2026 10:00:00 +0000\r\nMessage-ID: <" + strconv.Itoa(i) + "@example.org>\r\n" +
			"Content-Type: text/plain; charset=utf-8\r\n\r\n" + body
		hash, err := s.keep("raw", []byte(raw))
		if err != nil {
			b.Fatal(err)
		}
		t.Messages = append(t.Messages, msgRef{Hash: hash, MessageID: strconv.Itoa(i) + "@example.org", Kind: api.Comment,
			Date: when, Received: when, From: api.Person{Name: "Alice", Addr: "alice@example.org"}})
	}
	err = s.db.Update(func(tx *bolt.Tx) error {
		if err := putJSON(tx.Bucket(bucketRepos), []byte("id-proj"), repoRec{Name: "proj", Public: true}); err != nil {
			return err
		}
		return putThread(tx, "id-proj", t)
	})
	if err != nil {
		b.Fatal(err)
	}
	conf := defaults()
	conf.Domain = "forge.example"
	d := &Daemon{store: s, conf: &conf}
	for b.Loop() {
		rec := httptest.NewRecorder()
		d.getThread(rec, httptest.NewRequest(http.MethodGet, api.PathThread+"?repo=id-proj&num=1", nil))
		if rec.Code != http.StatusOK || !strings.Contains(rec.Body.String(), "Reply 29") {
			b.Fatal(rec.Code, rec.Body)
		}
	}
}
