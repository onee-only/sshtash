// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package serve

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"net"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"charm.land/log/v2"
	"github.com/go-git/go-billy/v6/util"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/config"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/limits"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/tests/utils/require"
)

// probe is a plugin that keeps what it is told, and refuses pushes to the
// ref its configuration names.
type probe struct {
	conf struct {
		Refuse string `toml:"refuse"`
	}
	mu      sync.Mutex
	started bool
	stopped chan struct{}
	changed []api.Changes
}

// probes are the probes made, the last one last.
var probes struct {
	sync.Mutex
	made []*probe
}

func init() {
	plugin.Register(plugin.Manifest{Name: "probe", New: func() plugin.Plugin {
		p := &probe{stopped: make(chan struct{})}
		probes.Lock()
		defer probes.Unlock()
		probes.made = append(probes.made, p)
		return p
	}})
}

// lastProbe is the probe made last.
func lastProbe(t *testing.T) *probe {
	t.Helper()
	probes.Lock()
	defer probes.Unlock()
	if len(probes.made) == 0 {
		t.Fatal("no probe was made")
	}
	return probes.made[len(probes.made)-1]
}

func (p *probe) Config() any { return &p.conf }

func (p *probe) Start(ctx context.Context, h api.Host) (plugin.Hooks, error) {
	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	h.Go("wait", func(ctx context.Context) error {
		<-ctx.Done()
		close(p.stopped)
		return nil
	})
	return plugin.Hooks{
		Changed: func(_ context.Context, _ api.RepoID, what api.Changes) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.changed = append(p.changed, what)
		},
		PreReceive: func(_ context.Context, _ api.Repo, u api.RefUpdate) error {
			if u.Name == p.conf.Refuse {
				return errors.New("probe refuses " + u.Name)
			}
			return nil
		},
	}, nil
}

// lockedBuffer is a buffer the log writes to from many goroutines.
type lockedBuffer struct {
	mu sync.Mutex
	b  bytes.Buffer
}

func (b *lockedBuffer) Write(p []byte) (int, error) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.Write(p)
}

func (b *lockedBuffer) String() string {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.b.String()
}

// freePort is a port nothing listens on, as far as can be told.
func freePort(t *testing.T) int {
	t.Helper()
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	return l.Addr().(*net.TCPAddr).Port
}

// keyFile is a new key, written where ssh reads it, and its public line.
func keyFile(t *testing.T) (path, line string) {
	t.Helper()
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	signer, err := gossh.NewSignerFromKey(priv)
	if err != nil {
		t.Fatal(err)
	}
	block, err := gossh.MarshalPrivateKey(priv, "")
	if err != nil {
		t.Fatal(err)
	}
	path = filepath.Join(t.TempDir(), "id_ed25519")
	if err := os.WriteFile(path, pem.EncodeToMemory(block), 0o600); err != nil {
		t.Fatal(err)
	}
	return path, strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey())))
}

// TestRun checks run serves what its configuration says, wired together:
// the catalog and repositories of its data directory, its admin, its
// limits and its plugins, configured, told of pushes and asked about them;
// that it warns of the storage left behind; and that it stops, plugins and
// all, once its context is done.
func TestRun(t *testing.T) {
	require.Binaries(t, "git", "ssh")
	var logged lockedBuffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })
	defer limits.Set(limits.Get())

	data := t.TempDir()
	st, err := load.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos.New(metadata.NewService(st.Store), git.NewPool(st.FS, 0)).Create(t.Context(), repos.Change{Name: "proj"}); err != nil {
		t.Fatal(err)
	}
	if err := util.WriteFile(st.FS, "left.git/HEAD", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	key, line := keyFile(t)
	cfg := config.Default()
	cfg.Storage.Data = data
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", freePort(t)
	cfg.Access.AdminKeys = []string{line}
	cfg.Limits.Pushes = 3
	cfg.Plugins = map[string]any{"probe": map[string]any{"refuse": "refs/heads/frozen"}}
	if err := cfg.Validate(); err != nil {
		t.Fatal(err)
	}

	if st, err = load.Open(data); err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran := make(chan error, 1)
	go func() { ran <- run(ctx, cfg, st, nil) }()
	addr := cfg.Server.Addr()
	for {
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case err := <-ran:
			t.Fatalf("run = %v before it listened", err)
		case <-time.After(10 * time.Millisecond):
		}
	}

	if got := limits.Get().Pushes; got != 3 {
		t.Errorf("Pushes limit %d, want the configuration's 3", got)
	}
	if _, err := os.Stat(filepath.Join(data, "host_ed25519")); err != nil {
		t.Errorf("no host key in the data directory: %v", err)
	}
	out := logged.String()
	if !strings.Contains(out, "left behind") || !strings.Contains(out, "left.git") {
		t.Errorf("no warning of left.git, left behind:\n%s", out)
	}
	if strings.Contains(out, "No admin") {
		t.Errorf("warned of no admin, with one configured:\n%s", out)
	}

	work := t.TempDir()
	gitIn := func(args ...string) (string, error) {
		cmd := exec.Command("git", args...)
		cmd.Dir = work
		cmd.Env = append(require.GitEnv(),
			"GIT_SSH_COMMAND=ssh -F /dev/null -o BatchMode=yes -o StrictHostKeyChecking=no -o UserKnownHostsFile=/dev/null"+
				" -o LogLevel=ERROR -o IdentitiesOnly=yes -i "+key+" -p "+strconv.Itoa(cfg.Server.Port),
			"GIT_CONFIG_NOSYSTEM=1", "GIT_CONFIG_GLOBAL=/dev/null", "GIT_TERMINAL_PROMPT=0")
		b, err := cmd.CombinedOutput()
		return string(b), err
	}
	for _, args := range [][]string{
		{"init", "-q", "-b", "main"},
		{"-c", "user.name=t", "-c", "user.email=t@example.com", "commit", "-q", "--allow-empty", "-m", "first"},
	} {
		if out, err := gitIn(args...); err != nil {
			t.Fatalf("git %v: %v\n%s", args, err, out)
		}
	}
	url := "ssh://" + addr + "/proj.git"
	if out, err := gitIn("push", url, "main", "main:frozen"); err == nil || !strings.Contains(out, "probe refuses refs/heads/frozen") {
		t.Errorf("push: %v\n%s", err, out)
	}
	if out, err := gitIn("ls-remote", url); err != nil || !strings.Contains(out, "refs/heads/main") || strings.Contains(out, "frozen") {
		t.Errorf("ls-remote: %v\n%s", err, out)
	}

	cancel()
	if err := <-ran; err != nil {
		t.Errorf("run = %v, once its context is done", err)
	}
	probed := lastProbe(t)
	select {
	case <-probed.stopped:
	default:
		t.Error("run returned with the plugin running")
	}
	probed.mu.Lock()
	defer probed.mu.Unlock()
	if !probed.started || !slices.Contains(probed.changed, api.ChangedRefs) {
		t.Errorf("the plugin started %v, was told %v; want the push's refs", probed.started, probed.changed)
	}
}

// TestRunAddrTaken checks run returns, with the error, when it cannot
// listen where it is to.
func TestRunAddrTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	defer limits.Set(limits.Get())
	cfg := config.Default()
	cfg.Storage.Data = t.TempDir()
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", l.Addr().(*net.TCPAddr).Port
	st, err := load.Open(cfg.Storage.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), cfg, st, nil); err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Errorf("run = %v, want the address in use", err)
	}
}
