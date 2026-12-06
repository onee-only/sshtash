// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package remote_test

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/plugin/utils/remote"
)

// daemon serves mux on a Unix socket of its own, and is its endpoint.
func daemon(t *testing.T, mux *http.ServeMux) string {
	t.Helper()
	dir, err := os.MkdirTemp("", "remote") // short: a socket's path is
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	endpoint := "unix://" + filepath.Join(dir, "d.sock")
	l, err := remote.Listen(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	srv := &http.Server{Handler: mux, ReadHeaderTimeout: time.Second}
	go func() { _ = srv.Serve(l) }()
	t.Cleanup(func() { _ = srv.Close() })
	return endpoint
}

func dial(t *testing.T, endpoint string, opts ...remote.Option) *remote.Client {
	t.Helper()
	c, err := remote.Dial(endpoint, opts...)
	if err != nil {
		t.Fatal(err)
	}
	return c
}

// TestHelloAndJSON checks a daemon is asked its version, and JSON sent and
// answered; and a status other than 2xx is an error saying it.
func TestHelloAndJSON(t *testing.T) {
	mux := http.NewServeMux()
	mux.Handle(remote.HelloPath, remote.HelloHandler("ci", 2))
	mux.HandleFunc("POST /double", func(w http.ResponseWriter, r *http.Request) {
		var n int
		if err := json.NewDecoder(r.Body).Decode(&n); err != nil {
			http.Error(w, err.Error(), http.StatusBadRequest)
			return
		}
		_ = json.NewEncoder(w).Encode(2 * n)
	})
	c := dial(t, daemon(t, mux))
	ctx := t.Context()
	if err := c.Hello(ctx, "ci", 2); err != nil {
		t.Errorf("Hello: %v", err)
	}
	if err := c.Hello(ctx, "ci", 3); !errors.Is(err, remote.ErrVersion) {
		t.Errorf("Hello at another protocol: %v", err)
	}
	var out int
	if err := c.JSON(ctx, http.MethodPost, "/double", 21, &out); err != nil || out != 42 {
		t.Errorf("JSON = %d, %v", out, err)
	}
	var status *remote.StatusError
	if err := c.JSON(ctx, http.MethodPost, "/double", "x", &out); !errors.As(err, &status) || status.Status != http.StatusBadRequest {
		t.Errorf("a bad request: %v", err)
	}
}

// TestUnavailable checks a daemon that is not there is ErrUnavailable, and
// one too slow, or answering too much, an error.
func TestUnavailable(t *testing.T) {
	c := dial(t, "unix:///nonexistent/d.sock")
	if err := c.Hello(t.Context(), "ci", 1); !errors.Is(err, remote.ErrUnavailable) {
		t.Errorf("no daemon: %v", err)
	}

	mux := http.NewServeMux()
	mux.HandleFunc("/slow", func(_ http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		_ = json.NewEncoder(w).Encode(strings.Repeat("x", 100))
	})
	c = dial(t, daemon(t, mux), remote.WithTimeout(50*time.Millisecond), remote.WithMaxResponse(50))
	// Given up by the Client's timeout, not the caller's.
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	if err := c.JSON(ctx, http.MethodGet, "/slow", nil, nil); err == nil || ctx.Err() != nil {
		t.Errorf("slow: %v, the caller's context %v", err, ctx.Err())
	}
	var s string
	if err := c.JSON(t.Context(), http.MethodGet, "/big", nil, &s); !errors.Is(err, remote.ErrTooLarge) {
		t.Errorf("big: %v", err)
	}
}

// TestCopy checks an answer is copied as it is, past the Client's limit
// and its timeout, and one other than 2xx is a *StatusError, nothing copied.
func TestCopy(t *testing.T) {
	big := strings.Repeat("0123456789", 100)
	mux := http.NewServeMux()
	mux.HandleFunc("/big", func(w http.ResponseWriter, _ *http.Request) {
		time.Sleep(100 * time.Millisecond)
		_, _ = w.Write([]byte(big))
	})
	mux.HandleFunc("/gone", func(w http.ResponseWriter, _ *http.Request) { http.Error(w, "no such thread", http.StatusNotFound) })
	c := dial(t, daemon(t, mux), remote.WithTimeout(50*time.Millisecond), remote.WithMaxResponse(50))
	var b strings.Builder
	if err := c.Copy(t.Context(), "/big", &b); err != nil || b.String() != big {
		t.Errorf("Copy = %d bytes, %v; want %d", b.Len(), err, len(big))
	}
	b.Reset()
	var status *remote.StatusError
	if err := c.Copy(t.Context(), "/gone", &b); !errors.As(err, &status) || status.Status != http.StatusNotFound || status.Body != "no such thread" || b.Len() != 0 {
		t.Errorf("Copy(/gone) = %q, %v", b.String(), err)
	}
	if err := dial(t, "unix:///nonexistent/d.sock").Copy(t.Context(), "/big", &b); !errors.Is(err, remote.ErrUnavailable) {
		t.Errorf("no daemon: %v", err)
	}
}

// TestFollow checks a follower gets the events published, in order, from
// where it left, waiting for those not published yet.
func TestFollow(t *testing.T) {
	feed := remote.NewFeed()
	first, _ := feed.Publish("one")
	second, _ := feed.Publish("two")
	// asked is closed as the follower asks for what is after "two": what
	// it then waits for.
	asked := make(chan struct{})
	mux := http.NewServeMux()
	mux.Handle("/events", http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Query().Get("after") == second {
			close(asked)
		}
		feed.Handler().ServeHTTP(w, r)
	}))
	c := dial(t, daemon(t, mux))

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got []string
	done := make(chan error, 1)
	go func() {
		done <- c.Follow(ctx, "/events", first, func(e remote.Event) (string, error) {
			var s string
			if err := json.Unmarshal(e.Data, &s); err != nil {
				return "", err
			}
			got = append(got, s)
			if s == "three" {
				cancel()
			}
			return e.Cursor, nil
		})
	}()
	select {
	case <-asked:
	case err := <-done:
		t.Fatalf("Follow ended before asking for more: %v", err)
	}
	_, _ = feed.Publish("three")
	if err := <-done; err != nil {
		t.Fatal(err)
	}
	if strings.Join(got, ",") != "two,three" {
		t.Errorf("followed %v", got)
	}
}

// TestFollowPaged checks a follower catches up on events kept that make
// together more than the largest answer it reads, a page at a time, and an
// event too large for one alone is not published.
func TestFollowPaged(t *testing.T) {
	feed := remote.NewFeed()
	const n = 600
	for i := range n {
		if _, err := feed.Publish(strings.Repeat("x", 3000) + strconv.Itoa(i)); err != nil {
			t.Fatal(err)
		}
	}
	if _, err := feed.Publish(strings.Repeat("x", remote.MaxEvent)); !errors.Is(err, remote.ErrEventTooLarge) {
		t.Errorf("an event too large: %v", err)
	}
	mux := http.NewServeMux()
	mux.Handle("/events", feed.Handler())
	c := dial(t, daemon(t, mux))

	ctx, cancel := context.WithTimeout(t.Context(), 10*time.Second)
	defer cancel()
	got := 0
	err := c.Follow(ctx, "/events", "", func(e remote.Event) (string, error) {
		var s string
		if err := json.Unmarshal(e.Data, &s); err != nil {
			return "", err
		}
		if want := strconv.Itoa(got); !strings.HasSuffix(s, "x"+want) {
			return "", fmt.Errorf("event %d is %q…", got, s[len(s)-8:])
		}
		if got++; got == n {
			cancel()
		}
		return e.Cursor, nil
	})
	if err != nil || got != n {
		t.Errorf("followed %d of %d, %v", got, n, err)
	}
}

// TestFollowRestarted checks a follower whose cursor is of the daemon
// before it restarted is given the new one's events from their start.
func TestFollowRestarted(t *testing.T) {
	old := remote.NewFeed()
	for range 5 {
		_, _ = old.Publish("old")
	}
	cursor, _ := old.Publish("old")

	feed := remote.NewFeed()
	mux := http.NewServeMux()
	mux.Handle("/events", feed.Handler())
	c := dial(t, daemon(t, mux))
	_, _ = feed.Publish("new")

	ctx, cancel := context.WithTimeout(t.Context(), 5*time.Second)
	defer cancel()
	var got string
	err := c.Follow(ctx, "/events", cursor, func(e remote.Event) (string, error) {
		_ = json.Unmarshal(e.Data, &got)
		cancel()
		return e.Cursor, nil
	})
	if err != nil || got != "new" {
		t.Errorf("followed %q, %v", got, err)
	}
}

// TestListenReplaces checks a socket left behind is replaced, and one a
// daemon listens on is not.
func TestListenReplaces(t *testing.T) {
	dir, err := os.MkdirTemp("", "remote")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = os.RemoveAll(dir) }()
	endpoint := "unix://" + filepath.Join(dir, "d.sock")
	l, err := remote.Listen(endpoint)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := remote.Listen(endpoint); err == nil {
		t.Error("listened where a daemon listens")
	}
	if fi, err := os.Stat(filepath.Join(dir, "d.sock")); err != nil || fi.Mode().Perm() != 0o600 {
		t.Errorf("the socket: %v, %v", fi.Mode(), err)
	}
	// As a daemon that died leaves it.
	if ul, ok := l.(interface{ SetUnlinkOnClose(bool) }); ok {
		ul.SetUnlinkOnClose(false)
	}
	_ = l.Close()
	l, err = remote.Listen(endpoint)
	if err != nil {
		t.Fatalf("a socket left behind: %v", err)
	}
	_ = l.Close()
}
