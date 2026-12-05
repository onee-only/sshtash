// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package gitserver serves a repository over https and ssh, as a forge
// elsewhere does, for tests of what fetches from and pushes to one.
package gitserver

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"encoding/pem"
	"errors"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	gogit "github.com/go-git/go-git/v6"
	"github.com/go-git/go-git/v6/backend"
	"github.com/go-git/go-git/v6/plumbing/cache"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/storage/filesystem"
	gossh "golang.org/x/crypto/ssh"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// Path is where a Server's repository is served, on every transport.
const Path = "/remote.git"

// Server is a repository, served.
type Server struct {
	// FS holds the repository, at Path: what it is served from, to change.
	FS billy.Filesystem
	// Builder built it, nil for an empty one: to commit to it.
	Builder *git_util.Builder

	pushes atomic.Int32
}

// New is a server of the repository fixture builds (nil for an empty
// one). It serves nothing until HTTPS or SSH.
func New(t testing.TB, fixture func(billy.Filesystem, string) *git_util.Builder) *Server {
	t.Helper()
	s := &Server{FS: memfs.New()}
	rel := strings.TrimPrefix(Path, "/")
	if fixture != nil {
		s.Builder = fixture(s.FS, rel)
		if err := s.Builder.Err(); err != nil {
			t.Fatal(err)
		}
		return s
	}
	if err := s.FS.MkdirAll(rel, 0o755); err != nil {
		t.Fatal(err)
	}
	dir, err := s.FS.Chroot(rel)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := gogit.Init(filesystem.NewStorage(dir, cache.NewObjectLRUDefault())); err != nil {
		t.Fatal(err)
	}
	return s
}

// Pushes is how many pushes the server was sent, over https.
func (s *Server) Pushes() int { return int(s.pushes.Load()) }

func (s *Server) backend() *backend.Backend {
	return backend.New(transport.NewFilesystemLoader(s.FS, false))
}

// HTTPS serves the repository over https until the test ends, asking for
// user and password if user is not "", and returns its URL and the PEM
// certificate that trusts it. (go-git's backend asks a push for some
// credentials, whatever they are.)
func (s *Server) HTTPS(t testing.TB, user, password string) (repoURL string, ca []byte) {
	t.Helper()
	b := s.backend()
	srv := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if user != "" {
			if u, p, ok := r.BasicAuth(); !ok || u != user || p != password {
				w.Header().Set("WWW-Authenticate", `Basic realm="git"`)
				http.Error(w, "who are you", http.StatusUnauthorized)
				return
			}
		}
		if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "git-receive-pack") {
			s.pushes.Add(1)
		}
		b.ServeHTTP(w, r)
	}))
	t.Cleanup(srv.Close)
	return srv.URL + Path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: srv.Certificate().Raw})
}

// SSH serves the repository over ssh, to client alone, with a host key of
// its own, until the test ends; it returns its address, host:port. As the
// test ends, the connections still open are closed, and what they run
// stopped.
func (s *Server) SSH(t testing.TB, client gossh.PublicKey) string {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	host, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	conf := &gossh.ServerConfig{PublicKeyCallback: func(_ gossh.ConnMetadata, k gossh.PublicKey) (*gossh.Permissions, error) {
		if string(k.Marshal()) != string(client.Marshal()) {
			return nil, errors.New("not you")
		}
		return nil, nil
	}}
	conf.AddHostKey(host)
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	var (
		wg    sync.WaitGroup
		mu    sync.Mutex
		conns = map[net.Conn]struct{}{}
	)
	t.Cleanup(func() {
		cancel()
		_ = l.Close()
		mu.Lock()
		for c := range conns {
			_ = c.Close()
		}
		mu.Unlock()
		done := make(chan struct{})
		go func() { wg.Wait(); close(done) }()
		select {
		case <-done:
		case <-time.After(10 * time.Second):
			t.Error("gitserver: connections still served after they were closed")
		}
	})
	b := s.backend()
	wg.Go(func() {
		for {
			c, err := l.Accept()
			if err != nil {
				return
			}
			mu.Lock()
			conns[c] = struct{}{}
			mu.Unlock()
			wg.Go(func() {
				serveSSH(ctx, c, conf, b)
				mu.Lock()
				delete(conns, c)
				mu.Unlock()
			})
		}
	})
	return l.Addr().String()
}

// serveSSH serves the git commands of the connection c, in ctx.
func serveSSH(ctx context.Context, c net.Conn, conf *gossh.ServerConfig, b *backend.Backend) {
	defer func() { _ = c.Close() }()
	sc, chans, reqs, err := gossh.NewServerConn(c, conf)
	if err != nil {
		return
	}
	defer func() { _ = sc.Close() }()
	go gossh.DiscardRequests(reqs)
	var wg sync.WaitGroup
	defer wg.Wait()
	for nc := range chans {
		ch, reqs, err := nc.Accept()
		if err != nil {
			return
		}
		wg.Go(func() { serveChannel(ctx, ch, reqs, b) })
	}
}

func serveChannel(ctx context.Context, ch gossh.Channel, reqs <-chan *gossh.Request, b *backend.Backend) {
	defer func() { _ = ch.Close() }()
	for req := range reqs {
		if req.Type != "exec" || len(req.Payload) < 4 {
			_ = req.Reply(req.Type == "env", nil)
			continue
		}
		_ = req.Reply(true, nil)
		svc, path, _ := strings.Cut(string(req.Payload[4:]), " ")
		err := b.Serve(ctx, io.NopCloser(ch), nopCloser{ch}, &backend.Request{
			URL: &url.URL{Path: strings.Trim(path, "'")}, Service: svc,
		})
		status := make([]byte, 4)
		if err != nil {
			binary.BigEndian.PutUint32(status, 1)
		}
		_, _ = ch.SendRequest("exit-status", false, status)
		return
	}
}

type nopCloser struct{ io.Writer }

func (nopCloser) Close() error { return nil }
