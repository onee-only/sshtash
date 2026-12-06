// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package serve_test

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/pem"
	"errors"
	"fmt"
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
	"github.com/spf13/cobra"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/cmd/sshtash/serve"
	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/metadata"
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
	changed []repos.Changes
}

// probes are the probes made, the last one last.
var probes struct {
	sync.Mutex
	made []*probe
}

func init() {
	plugin.Register(plugin.Manifest{Name: "probe", New: func() plugin.Agent {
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

func (p *probe) Start(ctx context.Context, h plugin.Host) (plugin.Hooks, error) {
	p.mu.Lock()
	p.started = true
	p.mu.Unlock()
	h.Go("wait", func(ctx context.Context) error {
		<-ctx.Done()
		close(p.stopped)
		return nil
	})
	return plugin.Hooks{
		Changed: func(_ context.Context, _ metadata.RepoID, what repos.Changes) {
			p.mu.Lock()
			defer p.mu.Unlock()
			p.changed = append(p.changed, what)
		},
		PreReceive: func(_ context.Context, _ metadata.Repo, u git.RefUpdate) error {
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

// TestServe checks "sshtash serve" serves what its configuration says,
// wired together:
// the catalog and repositories of its data directory, its admin and its
// plugins, configured, told of pushes and asked about them;
// that it warns of the storage left behind; and that it stops, plugins and
// all, once its context is done.
func TestServe(t *testing.T) {
	require.Binaries(t, "git", "ssh")
	var logged lockedBuffer
	log.SetOutput(&logged)
	t.Cleanup(func() { log.SetOutput(os.Stderr) })

	data := t.TempDir()
	st, err := load.Open(data)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := repos.New(metadata.NewService(st.Store), git.NewPool(st.Repos(), git.Limits{})).Create(t.Context(), repos.Change{Name: "proj"}); err != nil {
		t.Fatal(err)
	}
	if err := util.WriteFile(st.Repos(), "left.git/HEAD", []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	if err := st.Close(); err != nil {
		t.Fatal(err)
	}

	key, line := keyFile(t)
	port := freePort(t)
	conf := filepath.Join(t.TempDir(), "sshtash.toml")
	if err := os.WriteFile(conf, fmt.Appendf(nil, `
[server]
host = "127.0.0.1"
port = %d

[storage]
data = %q

[access]
admin_keys = [%q]

[plugins.probe]
refuse = "refs/heads/frozen"
`, port, data, line), 0o600); err != nil {
		t.Fatal(err)
	}

	t.Setenv(load.Env, "")
	root := &cobra.Command{Use: "sshtash", SilenceUsage: true, SilenceErrors: true}
	load.Register(root)
	root.AddCommand(serve.NewCmd())
	root.SetArgs([]string{"serve", "--config", conf})
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	ran := make(chan error, 1)
	go func() { ran <- root.ExecuteContext(ctx) }()
	addr := net.JoinHostPort("127.0.0.1", strconv.Itoa(port))
	for {
		conn, err := net.Dial("tcp", addr)
		if err == nil {
			_ = conn.Close()
			break
		}
		select {
		case err := <-ran:
			t.Fatalf("serve = %v before it listened", err)
		case <-time.After(10 * time.Millisecond):
		}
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
				" -o LogLevel=ERROR -o IdentitiesOnly=yes -i "+key+" -p "+strconv.Itoa(port),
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
		t.Errorf("serve = %v, once its context is done", err)
	}
	probed := lastProbe(t)
	select {
	case <-probed.stopped:
	default:
		t.Error("serve returned with the plugin running")
	}
	probed.mu.Lock()
	defer probed.mu.Unlock()
	if !probed.started || !slices.Contains(probed.changed, repos.ChangedRefs) {
		t.Errorf("the plugin started %v, was told %v; want the push's refs", probed.started, probed.changed)
	}
}
