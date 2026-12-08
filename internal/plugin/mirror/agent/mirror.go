// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package agent is the mirror plugin, as sshtash runs it: a repository may
// be a mirror of a remote (a pull mirror: fetched from, and not pushed to),
// and mirrored to remotes (push mirrors: pushed to as it changes), over
// https, http or ssh. The admin sets them in the Mirror section of the
// repository's Manage tab; credentials are in the configuration, each
// offered to its hosts alone.
package agent

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"encoding/hex"
	"encoding/pem"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"time"

	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/git/remote"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Name is the plugin's.
const Name = "mirror"

// Mirror is the plugin.
type Mirror struct {
	conf  Config
	host  plugin.Host
	store store
	queue *queue
	now   func() time.Time
	tick  time.Duration // how often what is due is looked for

	known sync.Mutex // known_hosts, as it is added to
}

// New is the plugin's agent, configured as defaults.
func New() plugin.Agent {
	return &Mirror{conf: defaults(), now: time.Now, tick: 30 * time.Second}
}

func (m *Mirror) Config() any { return &m.conf }

func (m *Mirror) Start(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
	m.host, m.store, m.queue = h, newStore(h.KV, h.Relabel), newQueue()
	if m.conf.KnownHosts == "" {
		m.conf.KnownHosts = filepath.Join(h.Dir, "known_hosts")
	}
	for _, name := range m.conf.names() {
		if key := m.conf.Credentials[name].SSHKey; key != "" {
			if err := ensureKey(key); err != nil {
				return plugin.Hooks{}, fmt.Errorf("credentials.%s: %w", name, err)
			}
		}
	}
	for range m.conf.Workers {
		h.Go("sync", m.work)
	}
	h.Go("schedule", m.schedule)
	return plugin.Hooks{Changed: m.changed, PreReceive: m.preReceive, Sections: m.sections, Labels: m.labels}, nil
}

// ensureKey makes an ed25519 key at path if there is none.
func ensureKey(path string) error {
	if _, err := os.Stat(path); err == nil {
		return nil
	} else if !errors.Is(err, os.ErrNotExist) {
		return err
	}
	_, priv, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	block, err := gossh.MarshalPrivateKey(priv, "sshtash mirror")
	if err != nil {
		return err
	}
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	return os.WriteFile(path, pem.EncodeToMemory(block), 0o600)
}

// publicKey is the authorized_keys line of the credential name's ssh key.
func (m *Mirror) publicKey(name string) (string, error) {
	c, ok := m.conf.Credentials[name]
	if !ok || c.SSHKey == "" {
		return "", fmt.Errorf("%s is no ssh key", name)
	}
	raw, err := os.ReadFile(c.SSHKey)
	if err != nil {
		return "", err
	}
	signer, err := gossh.ParsePrivateKey(raw)
	if err != nil {
		return "", err
	}
	return strings.TrimSpace(string(gossh.MarshalAuthorizedKey(signer.PublicKey()))) + " sshtash-mirror-" + name, nil
}

// changed is told a repository may have changed: a deleted one is
// forgotten, and the mirrors of one whose refs changed synced as they
// need.
func (m *Mirror) changed(ctx context.Context, id metadata.RepoID, what repos.Changes) {
	if what.Has(repos.ChangedCatalog) {
		if _, err := m.host.Repos.GetByPath(ctx, id); errors.Is(err, metadata.ErrNotFound) {
			if err := m.store.forget(id); err != nil {
				m.host.Logger.Error("Could not forget a deleted repository's mirrors", "id", id, "error", err)
			}
			return
		}
	}
	if !what.Has(repos.ChangedRefs) {
		return
	}
	ms, err := m.store.mirrors(id)
	if err != nil {
		m.host.Logger.Error("Could not read the mirrors", "id", id, "error", err)
		return
	}
	if ms.Pull != nil && ms.PullState.LastTry.IsZero() {
		m.queue.add(job{id: id})
	}
	if len(ms.Pushes) == 0 {
		return
	}
	fp, err := m.fingerprint(ctx, id)
	if err != nil {
		return
	}
	for _, p := range ms.Pushes {
		if ms.States[p.ID].Pushed != fp {
			m.queue.add(job{id: id, push: p.ID})
		}
	}
}

// fingerprint is the repository id's branches and tags, in one string.
func (m *Mirror) fingerprint(ctx context.Context, id metadata.RepoID) (string, error) {
	r, err := m.open(ctx, id)
	if err != nil {
		return "", err
	}
	refs, err := r.Refs(ctx)
	if err != nil {
		return "", err
	}
	names := make([]string, 0, len(refs))
	for name := range refs {
		if strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/tags/") {
			names = append(names, name)
		}
	}
	slices.Sort(names)
	h := sha256.New()
	for _, name := range names {
		fmt.Fprintf(h, "%s %s\n", name, refs[name])
	}
	return hex.EncodeToString(h.Sum(nil)), nil
}

// labels tags the pull mirrors "mirror", and notes what each is a mirror
// of: the URL, unless it is reached with credentials and v is not the
// admin, to whom it may say what is not theirs to know.
func (m *Mirror) labels(_ context.Context, repos []metadata.Repo, v access.Viewer) map[metadata.RepoID]ext.Label {
	ids := make([]metadata.RepoID, len(repos))
	for i, r := range repos {
		ids[i] = r.Path
	}
	pulls, err := m.store.pulls(ids)
	if err != nil {
		m.host.Logger.Error("Could not read the mirrors", "error", err)
		return nil
	}
	out := make(map[metadata.RepoID]ext.Label, len(pulls))
	for id, p := range pulls {
		note := "Mirror of " + p.URL
		if p.Credential != "" && !v.Admin {
			note = "Mirror"
		}
		out[id] = ext.Label{Tag: "mirror", Note: note}
	}
	return out
}

// preReceive refuses pushes to a pull mirror: its branches are the
// remote's.
func (m *Mirror) preReceive(_ context.Context, repo metadata.Repo, _ git.RefUpdate) error {
	ms, err := m.store.mirrors(repo.Path)
	if err != nil {
		return errors.New("could not tell whether the repository is a mirror")
	}
	if ms.Pull != nil {
		return fmt.Errorf("%s is a mirror of %s: push there", repo.Name, ms.Pull.URL)
	}
	return nil
}

// schedule has what is due synced: pull mirrors every interval, and
// mirrors that failed once they have waited, until ctx is done.
func (m *Mirror) schedule(ctx context.Context) error {
	t := time.NewTicker(m.tick)
	defer t.Stop()
	for {
		m.due()
		select {
		case <-ctx.Done():
			return nil
		case <-t.C:
		}
	}
}

func (m *Mirror) due() {
	jobs, err := m.store.jobs()
	if err != nil {
		m.host.Logger.Error("Could not read the mirrors", "error", err)
		return
	}
	now := m.now()
	for j, st := range jobs {
		switch {
		case j.push == "" && !now.Before(st.NextTry): // never tried, or its time
			m.queue.add(j)
		case j.push != "" && st.failing() && !now.Before(st.NextTry):
			m.queue.add(j)
		}
	}
}

// work syncs what is queued until ctx is done.
func (m *Mirror) work(ctx context.Context) error {
	for {
		j, ok := m.queue.take(ctx)
		if !ok {
			return nil
		}
		m.sync(ctx, j)
		m.queue.done(j)
	}
}

// syncNow has the mirror j synced at once.
func (m *Mirror) syncNow(j job) {
	m.queue.add(j)
}

// sync syncs the mirror j, and records how it went.
func (m *Mirror) sync(parent context.Context, j job) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(m.conf.Timeout))
	defer cancel()
	ms, err := m.store.mirrors(j.id)
	if err != nil {
		m.host.Logger.Error("Could not read the mirrors", "id", j.id, "error", err)
		return
	}
	var url, cred string
	var st State
	interval := time.Duration(m.conf.Interval)
	switch p := ms.pushByID(j.push); {
	case j.push == "" && ms.Pull != nil:
		url, cred, st = ms.Pull.URL, ms.Pull.Credential, ms.PullState
		if ms.Pull.Interval > 0 {
			interval = time.Duration(ms.Pull.Interval)
		}
	case p != nil:
		url, cred, st = p.URL, p.Credential, ms.States[p.ID]
	default:
		return // removed meanwhile
	}
	repo, err := m.host.Repos.GetByPath(ctx, j.id)
	if err != nil {
		return
	}
	st.LastTry, st.Refs, st.Note, st.Unknown = m.now(), nil, "", ""
	rem, err := m.remote(url, cred)
	if err == nil {
		if j.push == "" {
			err = m.pull(ctx, j, rem, &st)
		} else {
			err = m.push(ctx, j, rem, ms.pushByID(j.push).Keep, &st)
		}
	}
	if parent.Err() != nil {
		return // stopping: tried again as sshtash starts
	}
	m.settle(j, repo, &st, interval, err)
	if err := m.store.setState(j, st); err != nil {
		m.host.Logger.Error("Could not record a sync", "id", j.id, "error", err)
	}
}

func (m *Mirror) pull(ctx context.Context, j job, rem git.Remote, st *State) error {
	res, err := m.fetch(ctx, j.id, rem, git.SyncOptions{
		Force: true, Prune: true, FollowHead: true, MaxSize: int64(m.conf.MaxFetchSize),
	})
	st.Refs = res
	return err
}

func (m *Mirror) push(ctx context.Context, j job, rem git.Remote, keep bool, st *State) error {
	fp, err := m.fingerprint(ctx, j.id)
	if err != nil {
		return err
	}
	res, err := m.pushTo(ctx, j.id, rem, git.SyncOptions{Force: !keep, Prune: !keep})
	if errors.Is(err, git.ErrLocalEmpty) {
		st.Note, st.Pushed = "The repository has no branches or tags: nothing was pushed.", fp
		return nil
	}
	st.Refs = res
	if err == nil && !slices.ContainsFunc(res, func(r git.RefResult) bool { return r.Err != "" }) {
		st.Pushed = fp
	}
	return err
}

// settle records in st how the sync went, err its error, and when the
// mirror is next tried: a pull mirror every interval, its own or the
// plugin's.
func (m *Mirror) settle(j job, repo metadata.Repo, st *State, interval time.Duration, err error) {
	log := m.host.Logger.With("repo", repo.Name, "mirror", st.what(j))
	var unknown *git.UnknownHostError
	var changed *git.HostKeyChangedError
	switch {
	case err == nil:
		st.Err = ""
	case errors.As(err, &unknown):
		st.Err, st.Unknown = fmt.Sprintf("%s is an unknown host: trust it in Mirror, on the Manage tab", unknown.Host), unknown.Host
		if err := m.store.setPending(Pending{Host: unknown.Host, Fingerprint: unknown.Fingerprint, Line: unknown.Line, Seen: m.now()}); err != nil {
			log.Error("Could not record an unknown host", "error", err)
		}
	case errors.As(err, &changed):
		st.Err = fmt.Sprintf("%s offered the key %s, not the one %s has for it: if it was changed, edit the file",
			changed.Host, changed.Fingerprint, m.conf.KnownHosts)
	default:
		st.Err = err.Error()
	}
	if st.failing() {
		st.Failures++
		st.NextTry = st.LastTry.Add(backoff(st.Failures, interval))
		log.Warn("Mirror failed", "error", st.Err, "next", st.NextTry.Format(time.RFC3339))
		return
	}
	st.Failures, st.LastOK = 0, st.LastTry
	st.NextTry = time.Time{}
	if j.push == "" {
		st.NextTry = st.LastTry.Add(interval)
	}
	if len(st.Refs) > 0 {
		log.Info("Mirrored", "refs", len(st.Refs))
	}
}

// backoff is how long a mirror that failed n times running waits: a
// minute, doubled each time, up to interval.
func backoff(n int, interval time.Duration) time.Duration {
	d := time.Minute << min(n-1, 16)
	return min(d, interval)
}

// remote is url, with the credential named cred ("" for none).
func (m *Mirror) remote(url, cred string) (git.Remote, error) {
	end, err := remote.ParseURL(url)
	if err != nil {
		return git.Remote{}, err
	}
	rem := git.Remote{URL: url}
	for _, f := range m.conf.CAFiles {
		raw, err := os.ReadFile(f)
		if err != nil {
			return git.Remote{}, fmt.Errorf("ca_files: %w", err)
		}
		rem.CABundle = append(rem.CABundle, raw...)
	}
	if cred == "" {
		if end.Scheme == "ssh" {
			return git.Remote{}, errors.New("ssh needs a credential with an ssh_key")
		}
		return rem, nil
	}
	c, ok := m.conf.Credentials[cred]
	switch {
	case !ok:
		return git.Remote{}, fmt.Errorf("the credential %s is not configured", cred)
	case !slices.Contains(c.Hosts, end.Host):
		return git.Remote{}, fmt.Errorf("the credential %s is not offered to %s", cred, end.Host)
	case c.PasswordFile != "":
		raw, err := os.ReadFile(c.PasswordFile)
		if err != nil {
			return git.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
		rem.Auth = git.HTTPBasic(c.Username, strings.TrimRight(string(raw), "\r\n"))
	default:
		raw, err := os.ReadFile(c.SSHKey)
		if err != nil {
			return git.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
		if rem.Auth, err = git.SSHKey(raw, m.conf.KnownHosts); err != nil {
			return git.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
	}
	return rem, nil
}

// trust trusts the pending host, by the key of fingerprint the admin was
// shown, and syncs the repository id's mirrors that met it. A host that
// offered another key since, met again, is not trusted: it is that key
// that would be.
func (m *Mirror) trust(id metadata.RepoID, host, fingerprint string) error {
	pending, err := m.store.pending()
	if err != nil {
		return err
	}
	i := slices.IndexFunc(pending, func(p Pending) bool { return p.Host == host })
	switch {
	case i < 0:
		return fmt.Errorf("%s is not waiting to be trusted", host)
	case fingerprint == "" || pending[i].Fingerprint != fingerprint:
		return fmt.Errorf("%s offers another key than the one shown, %s: look at it again", host, pending[i].Fingerprint)
	}
	m.known.Lock()
	err = appendLine(m.conf.KnownHosts, pending[i].Line)
	m.known.Unlock()
	if err != nil {
		return err
	}
	if err := m.store.removePending(host); err != nil {
		return err
	}
	ms, err := m.store.mirrors(id)
	if err != nil {
		return err
	}
	if ms.Pull != nil && ms.PullState.Unknown == host {
		m.syncNow(job{id: id})
	}
	for _, p := range ms.Pushes {
		if ms.States[p.ID].Unknown == host {
			m.syncNow(job{id: id, push: p.ID})
		}
	}
	return nil
}

func appendLine(path, line string) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o700); err != nil {
		return err
	}
	f, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}
	_, err = f.WriteString(line + "\n")
	return errors.Join(err, f.Close())
}

// pushByID is the push mirror id, nil if there is none.
func (ms Mirrors) pushByID(id string) *Push {
	for i := range ms.Pushes {
		if ms.Pushes[i].ID == id && id != "" {
			return &ms.Pushes[i]
		}
	}
	return nil
}

// what says which mirror j is, for the log.
func (State) what(j job) string {
	if j.push == "" {
		return "pull"
	}
	return "push " + j.push
}

// queue is the mirrors to sync, each once however often it was added
// before it ran; one added as it runs runs again after.
type queue struct {
	mu      sync.Mutex
	order   []job
	queued  map[job]bool
	running map[job]bool
	again   map[job]bool
	wake    chan struct{}
}

func newQueue() *queue {
	return &queue{queued: map[job]bool{}, running: map[job]bool{}, again: map[job]bool{}, wake: make(chan struct{}, 1)}
}

func (q *queue) add(j job) {
	q.mu.Lock()
	switch {
	case q.queued[j]:
	case q.running[j]:
		q.again[j] = true
	default:
		q.queued[j] = true
		q.order = append(q.order, j)
	}
	q.mu.Unlock()
	select {
	case q.wake <- struct{}{}:
	default:
	}
}

// take is the next job, waiting for one; false once ctx is done.
func (q *queue) take(ctx context.Context) (job, bool) {
	for {
		q.mu.Lock()
		if len(q.order) > 0 {
			j := q.order[0]
			q.order = q.order[1:]
			delete(q.queued, j)
			q.running[j] = true
			more := len(q.order) > 0
			q.mu.Unlock()
			if more { // another worker may take the next
				select {
				case q.wake <- struct{}{}:
				default:
				}
			}
			return j, true
		}
		q.mu.Unlock()
		select {
		case <-ctx.Done():
			return job{}, false
		case <-q.wake:
		}
	}
}

func (q *queue) done(j job) {
	q.mu.Lock()
	delete(q.running, j)
	again := q.again[j]
	delete(q.again, j)
	q.mu.Unlock()
	if again {
		q.add(j)
	}
}

// idle reports whether nothing is queued or running: for tests.
func (q *queue) idle() bool {
	q.mu.Lock()
	defer q.mu.Unlock()
	return len(q.order) == 0 && len(q.running) == 0
}

// open is the repository id, as the catalog has it, to read; or
// metadata.ErrNotFound.
func (m *Mirror) open(ctx context.Context, id metadata.RepoID) (*git.Repository, error) {
	if _, err := m.host.Repos.GetByPath(ctx, id); err != nil {
		return nil, err
	}
	return m.host.Pool.Open(id)
}

// fetch brings the repository id's branches and tags to rem's, as
// sshtash's writes do (see plugin.Host.Manager), and returns the refs that
// changed.
func (m *Mirror) fetch(ctx context.Context, id metadata.RepoID, rem git.Remote, opts git.SyncOptions) ([]git.RefResult, error) {
	repo, err := m.host.Repos.GetByPath(ctx, id)
	if err != nil {
		return nil, err
	}
	var results []git.RefResult
	err = m.host.Manager.Write(ctx, repo, func(r *git.Repository) (bool, error) {
		var err error
		results, err = r.Fetch(ctx, rem, opts)
		return len(results) > 0, err
	})
	return results, err
}

// pushTo brings rem's branches and tags to the repository id's, and
// returns the refs it was to change: one the remote refused has an Err.
func (m *Mirror) pushTo(ctx context.Context, id metadata.RepoID, rem git.Remote, opts git.SyncOptions) ([]git.RefResult, error) {
	r, err := m.open(ctx, id)
	if err != nil {
		return nil, err
	}
	return r.Push(ctx, rem, opts)
}
