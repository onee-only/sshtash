// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"
	"github.com/go-git/go-billy/v6/memfs"
	"github.com/go-git/go-git/v6/backend"
	"github.com/go-git/go-git/v6/plumbing"
	"github.com/go-git/go-git/v6/plumbing/transport"
	"github.com/go-git/go-git/v6/plumbing/transport/ssh/knownhosts"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/plugin/api"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/gitserver"
)

// upstream is a repository served elsewhere, at gitserver.Path of its
// servers.
type upstream struct {
	*gitserver.Server
	fs billy.Filesystem
}

func newUpstream(t *testing.T, fixture func(billy.Filesystem, string) *git_util.Builder) *upstream {
	t.Helper()
	s := gitserver.New(t, fixture)
	return &upstream{Server: s, fs: s.FS}
}

// refs is what the upstream has now, opened afresh.
func (u *upstream) refs(t *testing.T) map[string]string {
	t.Helper()
	r, err := Open(u.fs, "remote.git")
	if err != nil {
		t.Fatal(err)
	}
	refs, err := r.mirroredRefs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	return refs
}

func (u *upstream) backend() *backend.Backend {
	return backend.New(transport.NewFilesystemLoader(u.fs, false))
}

// https serves u over https, asking for user and password if user is not
// "": its base URL, and the bundle that trusts it.
func (u *upstream) https(t *testing.T, user, password string) (base string, bundle []byte) {
	t.Helper()
	repoURL, ca := u.HTTPS(t, user, password)
	return strings.TrimSuffix(repoURL, gitserver.Path), ca
}

// newLocal is an empty repository of sshtash's.
func newLocal(t *testing.T) *Repository {
	t.Helper()
	fs := memfs.New()
	if err := Init(fs, "local.git"); err != nil {
		t.Fatal(err)
	}
	r, err := Open(fs, "local.git")
	if err != nil {
		t.Fatal(err)
	}
	return r
}

var mirror = SyncOptions{Force: true, Prune: true, FollowHead: true}

func TestParseRemoteURL(t *testing.T) {
	for raw, want := range map[string]string{
		"https://github.com/me/x.git": "https github.com",
		"http://h:8080/x":             "http h",
		"ssh://git@h:2222/x.git":      "ssh h",
		"git@github.com:me/x.git":     "ssh github.com",
	} {
		if e, err := ParseRemoteURL(raw); err != nil || e.Scheme+" "+e.Host != want {
			t.Errorf("%s: %+v, %v", raw, e, err)
		}
	}
	for _, raw := range []string{
		"https://me:token@github.com/x", "https://me@github.com/x", "ssh://me:pw@h/x",
		"file:///etc", "/srv/repo.git", "git://h/x", "https://github.com", "",
		"https://h/x.git?token=secret", "https://h/x.git?", "https://h/x.git#frag",
	} {
		if _, err := ParseRemoteURL(raw); !errors.Is(err, ErrRemoteURL) {
			t.Errorf("%s: %v, want ErrRemoteURL", raw, err)
		}
	}
}

// TestRemoteRefused checks what a Remote may not be: credentials over
// plain http, ssh without a key, a key for https.
func TestRemoteRefused(t *testing.T) {
	key, _ := testKey(t)
	for _, rem := range []Remote{
		{URL: "http://h/x", Auth: HTTPBasic("u", "p")},
		{URL: "ssh://h/x"},
		{URL: "https://h/x", Auth: key},
	} {
		if _, err := LsRemote(t.Context(), rem); !errors.Is(err, ErrRemoteURL) {
			t.Errorf("%+v: %v", rem.URL, err)
		}
	}
}

// TestFetchMirror checks a fetch makes the repository the remote's: its
// branches, tags and HEAD, and, as the remote changes, what it deletes.
func TestFetchMirror(t *testing.T) {
	up := newUpstream(t, git_util.Branched)
	base, bundle := up.https(t, "", "")
	rem := Remote{URL: base + "/remote.git", CABundle: bundle}
	local := newLocal(t)
	ctx := t.Context()

	res, err := local.Fetch(ctx, rem, mirror)
	if err != nil {
		t.Fatal(err)
	}
	want := up.refs(t)
	got, _ := local.mirroredRefs(ctx)
	if len(got) != 2 || !equalMaps(got, want) {
		t.Errorf("fetched %v, want %v", got, want)
	}
	if len(res) != 2 || res[0].Old != "" || res[0].New == "" {
		t.Errorf("results %+v", res)
	}
	if head, err := local.HeadRef(ctx); err != nil || head.Name != "feature/widget" {
		t.Errorf("HEAD = %+v, %v; want the remote's, feature/widget", head, err)
	}
	if res, err := local.Fetch(ctx, rem, mirror); err != nil || len(res) != 0 {
		t.Errorf("again: %+v, %v", res, err)
	}

	// The remote loses a branch: so does the mirror.
	remote, _ := Open(up.fs, "remote.git")
	if err := remote.storage.RemoveReference("refs/heads/feature/widget"); err != nil {
		t.Fatal(err)
	}
	res, err = local.Fetch(ctx, rem, mirror)
	if err != nil || len(res) != 1 || res[0].Name != "refs/heads/feature/widget" || res[0].New != "" {
		t.Errorf("pruned: %+v, %v", res, err)
	}
}

// TestFetchRefused checks an empty remote, or one sending more than the
// limit, changes nothing.
func TestFetchRefused(t *testing.T) {
	ctx := t.Context()
	empty := newUpstream(t, nil)
	base, bundle := empty.https(t, "", "")
	local := newLocal(t)
	if _, err := local.Fetch(ctx, Remote{URL: base + "/remote.git", CABundle: bundle}, mirror); !errors.Is(err, ErrRemoteEmpty) {
		t.Errorf("empty: %v", err)
	}

	up := newUpstream(t, git_util.LinearHistory)
	base, bundle = up.https(t, "", "")
	opts := mirror
	opts.MaxSize = 2048 // the advertisement, not the pack
	if _, err := local.Fetch(ctx, Remote{URL: base + "/remote.git", CABundle: bundle}, opts); !errors.Is(err, ErrTooLarge) {
		t.Errorf("too large: %v", err)
	}
	if got, _ := local.mirroredRefs(ctx); len(got) != 0 {
		t.Errorf("a refused fetch left %v", got)
	}
}

// TestPushMirror checks a push makes the remote the repository's, with
// the credentials it asks for, deleting what it has besides.
func TestPushMirror(t *testing.T) {
	ctx := t.Context()
	local, _ := build(t, git_util.Tagged)
	up := newUpstream(t, git_util.Branched) // with branches of its own
	base, bundle := up.https(t, "me", "s3cret")
	rem := Remote{URL: base + "/remote.git", CABundle: bundle}

	// The remote has a ref no mirror is of: a pull request's.
	upRepo, _ := Open(up.fs, "remote.git")
	pr := plumbing.NewHashReference("refs/pull/1/head", plumbing.NewHash(must(upRepo.mirroredRefs(ctx))["refs/heads/feature/widget"]))
	if err := upRepo.storage.SetReference(pr); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Push(ctx, rem, mirror); err == nil {
		t.Error("pushed without credentials")
	}
	rem.Auth = HTTPBasic("me", "s3cret")
	res, err := local.Push(ctx, rem, mirror)
	if err != nil {
		t.Fatal(err)
	}
	want, _ := local.mirroredRefs(ctx)
	if got := up.refs(t); !equalMaps(got, want) {
		t.Errorf("remote %v, want %v", got, want)
	}
	for _, r := range res {
		if r.Err != "" {
			t.Errorf("%s: %s", r.Name, r.Err)
		}
	}
	if res, err := local.Push(ctx, rem, mirror); err != nil || len(res) != 0 {
		t.Errorf("again: %+v, %v", res, err)
	}
	if _, err := must(Open(up.fs, "remote.git")).storage.Reference("refs/pull/1/head"); err != nil {
		t.Errorf("the remote's pull request ref went: %v", err)
	}

	if _, err := newLocal(t).Push(ctx, rem, mirror); !errors.Is(err, ErrLocalEmpty) {
		t.Errorf("an empty repository pushed: %v", err)
	}
}

// TestPushKeep checks a push without force leaves a branch the remote
// has moved elsewhere, saying so, pushes the one it may, and leaves the
// remote's own.
func TestPushKeep(t *testing.T) {
	ctx := t.Context()
	local, _ := build(t, git_util.Branched)
	up := newUpstream(t, nil)
	base, bundle := up.https(t, "u", "p")
	rem := Remote{URL: base + "/remote.git", CABundle: bundle, Auth: HTTPBasic("u", "p")}
	if _, err := local.Push(ctx, rem, mirror); err != nil {
		t.Fatal(err)
	}
	ours := must(local.mirroredRefs(ctx))
	feature, main := "refs/heads/feature/widget", ""
	for name := range ours {
		if name != feature {
			main = name // the fixture's other branch
		}
	}
	first := must(local.Commit(ctx, "feature/widget~1")).Hash
	// The remote's main moves to the feature, elsewhere than ours; its
	// feature back, behind ours; and it has a branch of its own.
	remote, _ := Open(up.fs, "remote.git")
	for name, hash := range map[string]string{main: ours[feature], feature: first, "refs/heads/theirs": first} {
		if err := remote.storage.SetReference(plumbing.NewHashReference(plumbing.ReferenceName(name), plumbing.NewHash(hash))); err != nil {
			t.Fatal(err)
		}
	}

	res, err := local.Push(ctx, rem, SyncOptions{})
	if err != nil {
		t.Fatal(err)
	}
	if len(res) != 2 || res[0].Name != feature || res[0].Err != "" || res[0].New != ours[feature] ||
		res[1].Name != main || !strings.Contains(res[1].Err, "moved elsewhere") || res[1].New != ours[feature] {
		t.Errorf("results %+v", res)
	}
	if got := up.refs(t); got[main] != ours[feature] || got[feature] != ours[feature] || got["refs/heads/theirs"] != first {
		t.Errorf("remote %v", got)
	}
}

// equalMaps reports whether a and b are the same.
func equalMaps(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// testKey is an ssh key, as an Auth trusting no host yet, and its signer.
func testKey(t *testing.T) (Auth, gossh.Signer) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	auth, err := SSHKey(pem.EncodeToMemory(block), filepath.Join(t.TempDir(), "known_hosts"))
	if err != nil {
		t.Fatal(err)
	}
	return auth, auth.(api.KeyAuth).Signer
}

// TestSSH checks an ssh remote's host is checked against known_hosts: an
// unknown one refused with the line to trust it, then trusted, then one
// whose key changed refused.
func TestSSH(t *testing.T) {
	ctx := t.Context()
	up := newUpstream(t, git_util.LinearHistory)
	auth, signer := testKey(t)
	addr := up.SSH(t, signer.PublicKey())
	rem := Remote{URL: "ssh://git@" + addr + "/remote.git", Auth: auth}

	local := newLocal(t)
	_, err := local.Fetch(ctx, rem, mirror)
	var unknown *UnknownHostError
	if !errors.As(err, &unknown) || unknown.Line == "" || !strings.HasPrefix(unknown.Fingerprint, "SHA256:") {
		t.Fatalf("an unknown host: %v", err)
	}
	if err := os.WriteFile(auth.(api.KeyAuth).KnownHosts, []byte(unknown.Line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := local.Fetch(ctx, rem, mirror); err != nil {
		t.Fatalf("a trusted host: %v", err)
	}
	if got := up.refs(t); !equalMaps(got, must(local.mirroredRefs(ctx))) {
		t.Errorf("fetched %v", got)
	}

	// Another server at the same address: another key.
	addr2 := up.SSH(t, signer.PublicKey())
	line := strings.Replace(unknown.Line, knownhosts.Normalize(addr), knownhosts.Normalize(addr2), 1)
	if err := os.WriteFile(auth.(api.KeyAuth).KnownHosts, []byte(line+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	rem.URL = "ssh://git@" + addr2 + "/remote.git"
	var changed *HostKeyChangedError
	if _, err := local.Fetch(ctx, rem, mirror); !errors.As(err, &changed) {
		t.Errorf("a changed key: %v", err)
	}
}

func must[T any](v T, err error) T {
	if err != nil {
		panic(err)
	}
	return v
}

// TestRedirectDropsCredentials checks credentials go to the remote's
// origin alone: a redirect elsewhere goes without them. (One to plain http
// is refused outright.)
func TestRedirectDropsCredentials(t *testing.T) {
	up := newUpstream(t, git_util.LinearHistory)
	var mu sync.Mutex
	var leaked, hit bool
	b := up.backend()
	// Another origin, another port: httptest's servers share a certificate.
	other := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		leaked = leaked || r.Header.Get("Authorization") != ""
		hit = true
		mu.Unlock()
		b.ServeHTTP(w, r)
	}))
	defer other.Close()
	origin := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		http.Redirect(w, r, other.URL+r.URL.RequestURI(), http.StatusFound)
	}))
	defer origin.Close()
	bundle := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: origin.Certificate().Raw})
	refs, err := LsRemote(t.Context(), Remote{URL: origin.URL + "/remote.git", Auth: HTTPBasic("u", "secret"), CABundle: bundle})
	if err != nil || len(refs) == 0 {
		t.Errorf("the redirect: %d refs, %v", len(refs), err)
	}
	mu.Lock()
	defer mu.Unlock()
	if !hit {
		t.Fatal("the redirect was not followed: nothing is checked")
	}
	if leaked {
		t.Error("the credentials followed the redirect")
	}
}

// TestRemoteLetsGo checks what reaching a remote over https opens is let
// go of as it is done: its connections, and the goroutines that keep
// them, do not pile up.
func TestRemoteLetsGo(t *testing.T) {
	up := newUpstream(t, git_util.LinearHistory)
	base, ca := up.https(t, "", "")
	rem := Remote{URL: base + gitserver.Path, CABundle: ca}
	if _, err := LsRemote(t.Context(), rem); err != nil {
		t.Fatal(err)
	}
	before := runtime.NumGoroutine()
	for range 20 {
		if _, err := LsRemote(t.Context(), rem); err != nil {
			t.Fatal(err)
		}
	}
	// What closes winds down on its own: wait for it a while.
	deadline := time.Now().Add(5 * time.Second)
	for runtime.NumGoroutine() > before+4 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if after := runtime.NumGoroutine(); after > before+4 {
		t.Errorf("%d goroutines before, %d after 20 more", before, after)
	}
}
