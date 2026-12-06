// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package server

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"testing/synctest"
	"time"

	"charm.land/ssh"
)

// fakeSession records what a watch does to it.
type fakeSession struct {
	ssh.Session
	mu     sync.Mutex
	stderr bytes.Buffer
	status int
	closed bool
}

func (s *fakeSession) Stderr() io.ReadWriter { return lockedBuffer{s} }
func (s *fakeSession) Exit(code int) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.status = code
	return nil
}
func (s *fakeSession) Close() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closed = true
	return nil
}

// state is what was said, the exit status, and whether it was closed.
func (s *fakeSession) state() (string, int, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()
	return s.stderr.String(), s.status, s.closed
}

type lockedBuffer struct{ s *fakeSession }

func (b lockedBuffer) Read(p []byte) (int, error) { return 0, io.EOF }
func (b lockedBuffer) Write(p []byte) (int, error) {
	b.s.mu.Lock()
	defer b.s.mu.Unlock()
	return b.s.stderr.Write(p)
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }

// TestGitWatch checks a command that goes the timeout without data is
// ended, told why, and one with data meanwhile is not; on synctest's clock.
func TestGitWatch(t *testing.T) {
	const timeout = 50 * time.Millisecond
	ended := func(t *testing.T, s *fakeSession) string {
		t.Helper()
		said, status, closed := s.state()
		if !closed {
			t.Fatal("not ended")
		}
		if status != 1 {
			t.Errorf("exit status %d, want 1", status)
		}
		return said
	}

	t.Run("waiting", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &fakeSession{}
			w := watchGit(s, timeout)
			defer w.done()
			time.Sleep(timeout - time.Millisecond)
			if _, _, closed := s.state(); closed {
				t.Fatal("ended before the timeout")
			}
			time.Sleep(2 * time.Millisecond)
			if said := ended(t, s); !strings.Contains(said, "the server is busy") {
				t.Errorf("said %q", said)
			}
		})
	})

	t.Run("stalled", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &fakeSession{}
			w := watchGit(s, timeout)
			defer w.done()
			_, _ = w.out(nopCloser{io.Discard}).Write([]byte("refs"))
			time.Sleep(timeout + time.Millisecond)
			if said := ended(t, s); !strings.Contains(said, "closed after 50ms without data") {
				t.Errorf("said %q", said)
			}
		})
	})

	t.Run("busy", func(t *testing.T) {
		synctest.Test(t, func(t *testing.T) {
			s := &fakeSession{}
			w := watchGit(s, timeout)
			in := w.in(strings.NewReader(strings.Repeat("x", 100)))
			out := w.out(nopCloser{io.Discard})
			buf := make([]byte, 1)
			for i := range 8 { // 160ms, data every 20
				time.Sleep(timeout * 2 / 5)
				if i%2 == 0 {
					_, _ = in.Read(buf)
				} else {
					_, _ = out.Write(buf)
				}
			}
			w.done()
			time.Sleep(2 * timeout)
			if said, _, closed := s.state(); closed || said != "" {
				t.Errorf("ended with data coming, or after done: %q, %v", said, closed)
			}
		})
	})

	if w := watchGit(&fakeSession{}, 0); w != nil {
		t.Error("watching without a timeout")
	}
	var none *gitWatch
	r := strings.NewReader("")
	if none.in(r) != r {
		t.Error("an unwatched reader was wrapped")
	}
	none.done()
}

// TestGitIdle checks a fetch that stalls is ended, and the client told why.
func TestGitIdle(t *testing.T) {
	f := startWith(t, func(o *Options) { o.GitIdleTimeout = 300 * time.Millisecond })
	sess, _ := f.session(t)
	var out, errOut bytes.Buffer
	sess.Stdout, sess.Stderr = &out, &errOut
	stdin, err := sess.StdinPipe() // never written: a client stalled
	if err != nil {
		t.Fatal(err)
	}
	defer stdin.Close()
	err = sess.Run("git-upload-pack /tagged.git")
	if err == nil || !strings.Contains(errOut.String(), "sshtash: closed after 300ms without data") {
		t.Errorf("Run = %v, stderr %q", err, errOut.String())
	}
	if !strings.Contains(out.String(), f.heads["tagged"]) {
		t.Errorf("the refs were not advertised first: %q", out.String())
	}
}
