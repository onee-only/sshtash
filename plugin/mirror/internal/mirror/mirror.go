// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package mirror is the mirror plugin: a repository may be a mirror of a
// remote (a pull mirror: fetched from, and not pushed to), and mirrored to
// remotes (push mirrors: pushed to as it changes), over https, http or
// ssh. The admin sets them on the repository's Mirror tab; credentials are
// in the configuration, each offered to its hosts alone.
package mirror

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

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/tui"
)

// Name is the plugin's.
const Name = "mirror"

// Mirror is the plugin.
type Mirror struct {
	conf  Config
	host  api.Host
	store store
	queue *queue
	// syncing is whether mirrors are synced here: when serving.
	syncing bool

	now  func() time.Time
	tick time.Duration // how often what is due is looked for

	known sync.Mutex // known_hosts, as it is added to
}

// New is the plugin, configured as defaults.
func New() plugin.Plugin {
	return &Mirror{conf: defaults(), now: time.Now, tick: 30 * time.Second}
}

func (m *Mirror) Config() any { return &m.conf }

func (m *Mirror) Start(_ context.Context, h api.Host) (plugin.Hooks, error) {
	m.host, m.store, m.queue = h, newStore(h.KV(), h.Relabel), newQueue()
	if m.conf.KnownHosts == "" {
		m.conf.KnownHosts = api.Path(filepath.Join(h.Dir(), "known_hosts"))
	}
	for _, name := range m.conf.names() {
		if key := m.conf.Credentials[name].SSHKey; key != "" {
			if err := ensureKey(string(key)); err != nil {
				return plugin.Hooks{}, fmt.Errorf("credentials.%s: %w", name, err)
			}
		}
	}
	// Mirrors sync while serving: the local TUI, which ends with its
	// session, sets them only.
	m.syncing = h.Mode() == api.Serve
	if m.syncing {
		for range m.conf.Workers {
			h.Go("sync", m.work)
		}
		h.Go("schedule", m.schedule)
	}
	return plugin.Hooks{Changed: m.changed, PreReceive: m.preReceive, Tabs: m.tabs, Labels: m.labels}, nil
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
	raw, err := os.ReadFile(string(c.SSHKey))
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
func (m *Mirror) changed(ctx context.Context, id api.RepoID, what api.Changes) {
	if what.Has(api.ChangedCatalog) {
		if _, err := m.host.Repos().ByID(ctx, id); errors.Is(err, api.ErrNotFound) {
			if err := m.store.forget(id); err != nil {
				m.host.Logger().Error("Could not forget a deleted repository's mirrors", "id", id, "error", err)
			}
			return
		}
	}
	if !m.syncing || !what.Has(api.ChangedRefs) {
		return
	}
	ms, err := m.store.mirrors(id)
	if err != nil {
		m.host.Logger().Error("Could not read the mirrors", "id", id, "error", err)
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
func (m *Mirror) fingerprint(ctx context.Context, id api.RepoID) (string, error) {
	r, err := m.host.Open(ctx, id)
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
func (m *Mirror) labels(_ context.Context, repos []api.Repo, v api.Viewer) map[api.RepoID]tui.Label {
	ids := make([]api.RepoID, len(repos))
	for i, r := range repos {
		ids[i] = r.Path
	}
	pulls, err := m.store.pulls(ids)
	if err != nil {
		m.host.Logger().Error("Could not read the mirrors", "error", err)
		return nil
	}
	out := make(map[api.RepoID]tui.Label, len(pulls))
	for id, p := range pulls {
		note := "Mirror of " + p.URL
		if p.Credential != "" && !v.Admin {
			note = "Mirror"
		}
		out[id] = tui.Label{Tag: "mirror", Note: note}
	}
	return out
}

// preReceive refuses pushes to a pull mirror: its branches are the
// remote's.
func (m *Mirror) preReceive(_ context.Context, repo api.Repo, _ api.RefUpdate) error {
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
		m.host.Logger().Error("Could not read the mirrors", "error", err)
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

// syncNow has the mirror j synced at once, if mirrors sync here.
func (m *Mirror) syncNow(j job) bool {
	if m.syncing {
		m.queue.add(j)
	}
	return m.syncing
}

// sync syncs the mirror j, and records how it went.
func (m *Mirror) sync(parent context.Context, j job) {
	ctx, cancel := context.WithTimeout(parent, time.Duration(m.conf.Timeout))
	defer cancel()
	ms, err := m.store.mirrors(j.id)
	if err != nil {
		m.host.Logger().Error("Could not read the mirrors", "id", j.id, "error", err)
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
	repo, err := m.host.Repos().ByID(ctx, j.id)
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
		m.host.Logger().Error("Could not record a sync", "id", j.id, "error", err)
	}
}

func (m *Mirror) pull(ctx context.Context, j job, rem api.Remote, st *State) error {
	res, err := m.host.Fetch(ctx, j.id, rem, api.SyncOptions{
		Force: true, Prune: true, FollowHead: true, MaxSize: int64(m.conf.MaxFetchSize),
	})
	st.Refs = res
	return err
}

func (m *Mirror) push(ctx context.Context, j job, rem api.Remote, keep bool, st *State) error {
	fp, err := m.fingerprint(ctx, j.id)
	if err != nil {
		return err
	}
	res, err := m.host.Push(ctx, j.id, rem, api.SyncOptions{Force: !keep, Prune: !keep})
	if errors.Is(err, api.ErrLocalEmpty) {
		st.Note, st.Pushed = "The repository has no branches or tags: nothing was pushed.", fp
		return nil
	}
	st.Refs = res
	if err == nil && !slices.ContainsFunc(res, func(r api.RefResult) bool { return r.Err != "" }) {
		st.Pushed = fp
	}
	return err
}

// settle records in st how the sync went, err its error, and when the
// mirror is next tried: a pull mirror every interval, its own or the
// plugin's.
func (m *Mirror) settle(j job, repo api.Repo, st *State, interval time.Duration, err error) {
	log := m.host.Logger().With("repo", repo.Name, "mirror", st.what(j))
	var unknown *api.UnknownHostError
	var changed *api.HostKeyChangedError
	switch {
	case err == nil:
		st.Err = ""
	case errors.As(err, &unknown):
		st.Err, st.Unknown = fmt.Sprintf("%s is an unknown host: trust it on the Mirror tab", unknown.Host), unknown.Host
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
func (m *Mirror) remote(url, cred string) (api.Remote, error) {
	end, err := m.host.ParseRemoteURL(url)
	if err != nil {
		return api.Remote{}, err
	}
	rem := api.Remote{URL: url}
	for _, f := range m.conf.CAFiles {
		raw, err := os.ReadFile(string(f))
		if err != nil {
			return api.Remote{}, fmt.Errorf("ca_files: %w", err)
		}
		rem.CABundle = append(rem.CABundle, raw...)
	}
	if cred == "" {
		if end.Scheme == "ssh" {
			return api.Remote{}, errors.New("ssh needs a credential with an ssh_key")
		}
		return rem, nil
	}
	c, ok := m.conf.Credentials[cred]
	switch {
	case !ok:
		return api.Remote{}, fmt.Errorf("the credential %s is not configured", cred)
	case !slices.Contains(c.Hosts, end.Host):
		return api.Remote{}, fmt.Errorf("the credential %s is not offered to %s", cred, end.Host)
	case c.PasswordFile != "":
		raw, err := os.ReadFile(string(c.PasswordFile))
		if err != nil {
			return api.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
		rem.Auth = api.HTTPBasic(c.Username, strings.TrimRight(string(raw), "\r\n"))
	default:
		raw, err := os.ReadFile(string(c.SSHKey))
		if err != nil {
			return api.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
		if rem.Auth, err = api.SSHKey(raw, string(m.conf.KnownHosts)); err != nil {
			return api.Remote{}, fmt.Errorf("credentials.%s: %w", cred, err)
		}
	}
	return rem, nil
}

// trust trusts the pending host, by the key of fingerprint the admin was
// shown, and syncs the repository id's mirrors that met it. A host that
// offered another key since, met again, is not trusted: it is that key
// that would be.
func (m *Mirror) trust(id api.RepoID, host, fingerprint string) error {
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
	err = appendLine(string(m.conf.KnownHosts), pending[i].Line)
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
