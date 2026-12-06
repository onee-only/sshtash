// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package command

import (
	"io"
	"sync"
	"sync/atomic"
	"time"

	"charm.land/ssh"
	"charm.land/wish/v2"

	"github.com/onee-only/sshtash/internal/utils/units"
)

// gitWatch ends a git command whose client goes timeout without sending or
// being sent anything: one stalled, or gone without hanging up, which would
// otherwise hold its pack slot for as long as the connection lasts. A
// command still waiting for a slot when it runs out is told the server is
// busy; one under way, that it took too long.
type gitWatch struct {
	sess    ssh.Session
	timeout time.Duration
	last    atomic.Int64 // when anything was last read or written, in UnixNano
	written atomic.Bool  // whether anything was written yet
	timer   *time.Timer
	stop    sync.Once
	ended   atomic.Bool // whether done was called
}

// watchGit starts watching sess, for a git command; nil if timeout is not
// positive. Its reader and writer are the session's, watched. The caller
// calls done when the command is.
func watchGit(sess ssh.Session, timeout time.Duration) *gitWatch {
	if timeout <= 0 {
		return nil
	}
	w := &gitWatch{sess: sess, timeout: timeout}
	w.last.Store(time.Now().UnixNano())
	// Made stopped, then set going: check uses it, which it could
	// otherwise run before it is set.
	w.timer = time.AfterFunc(time.Hour, w.check)
	w.timer.Stop()
	w.timer.Reset(timeout)
	return w
}

// check ends the command if it has been idle long enough, or looks again
// when it would have been.
func (w *gitWatch) check() {
	if w.ended.Load() {
		return
	}
	idle := time.Since(time.Unix(0, w.last.Load()))
	if idle < w.timeout {
		w.timer.Reset(w.timeout - idle)
		return
	}
	w.stop.Do(func() {
		if w.written.Load() {
			wish.Errorln(w.sess, "sshtash: closed after "+units.Duration(w.timeout).String()+" without data")
		} else {
			// Nothing written: the refs are written first thing, once the
			// command has its slot.
			wish.Errorln(w.sess, "sshtash: the server is busy; try again later")
		}
		_ = w.sess.Exit(1)
		_ = w.sess.Close()
	})
}

// done stops watching.
func (w *gitWatch) done() {
	if w != nil {
		w.ended.Store(true)
		w.stop.Do(func() {})
		w.timer.Stop()
	}
}

// in is what the client sends, watched.
func (w *gitWatch) in(r io.Reader) io.Reader {
	if w == nil {
		return r
	}
	return watchedReader{r, w}
}

// out is what the client is sent, watched.
func (w *gitWatch) out(wc io.WriteCloser) io.WriteCloser {
	if w == nil {
		return wc
	}
	return watchedWriter{wc, w}
}

type watchedReader struct {
	r io.Reader
	w *gitWatch
}

func (r watchedReader) Read(p []byte) (int, error) {
	n, err := r.r.Read(p)
	if n > 0 {
		r.w.last.Store(time.Now().UnixNano())
	}
	return n, err
}

type watchedWriter struct {
	io.WriteCloser
	w *gitWatch
}

func (w watchedWriter) Write(p []byte) (int, error) {
	n, err := w.WriteCloser.Write(p)
	if n > 0 {
		w.w.last.Store(time.Now().UnixNano())
		w.w.written.Store(true)
	}
	return n, err
}
