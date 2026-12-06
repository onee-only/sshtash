// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package agent is the mail plugin, as sshtash runs it: it tells its daemon,
// sshtash-mail, of the repositories, follows what the daemon takes, and
// shows a repository's issues and patches on its Issues and Patches tabs,
// numbered as one sequence. What is said is said by mail; the tabs read,
// and the admin opens, closes and hides, and says on the Manage tab what a
// repository takes by mail.
package agent

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"
	"strings"
	"sync"
	"time"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/signal"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/plugin/utils/remote"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/kv"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/internal/utils/units"
)

// Name is the plugin's.
const Name = "mail"

// Config is [plugins.mail].
type Config struct {
	// Endpoint is where sshtash-mail answers: its socket.
	Endpoint string `toml:"endpoint"`
	// Timeout is how long the daemon is given to answer.
	Timeout units.Duration `toml:"timeout"`
	// MaxSeries is how large a series' patches may be, to show.
	MaxSeries units.Size `toml:"max_series"`
}

// Validate checks the configuration.
func (c *Config) Validate() error {
	switch {
	case c.Endpoint == "":
		return errors.New("endpoint is not set: where sshtash-mail answers, unix:///path")
	case c.Timeout <= 0:
		return errors.New("timeout is not positive")
	case c.MaxSeries <= 0:
		return errors.New("max_series is not positive")
	}
	if _, err := remote.Dial(c.Endpoint); err != nil {
		return fmt.Errorf("endpoint: %w", err)
	}
	return nil
}

// Mail is the plugin.
type Mail struct {
	conf   Config
	host   plugin.Host
	client *remote.Client // what is small
	big    *remote.Client // a series' patches

	sync chan struct{} // the repositories are to be told the daemon

	mu     sync.Mutex
	domain string
	counts map[metadata.RepoID]api.Counts
	// accepts is what each public repository takes by mail.
	accepts map[metadata.RepoID]api.Accepts
	// changes tells each repository's tabs of a kind of its events of
	// that kind, to read again.
	changes map[changeKey]*signal.Signal
	// events counts the events followed and what is set to be taken, and
	// told and set are each repository's count as its last event was and
	// as what it takes was last set: newer than a list asked for before
	// it answers.
	events uint64
	told   map[metadata.RepoID]uint64
	set    map[metadata.RepoID]uint64

	up bool // the daemon answered last
}

// New is the plugin's agent, configured as defaults.
func New() plugin.Agent {
	return &Mail{conf: Config{Timeout: units.Duration(10 * time.Second), MaxSeries: 32 << 20}}
}

func (m *Mail) Config() any { return &m.conf }

// The KV: the daemon's domain, and each repository's counts and what it
// takes (kept), for labels while the daemon does not answer.
var (
	keyDomain    = []byte("domain")
	bucketCounts = []byte("counts")
)

// kept is what the KV keeps of a repository.
type kept struct {
	api.Counts
	Accepts api.Accepts `json:"accepts,omitempty"`
}

func (m *Mail) Start(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
	var err error
	timeout := remote.WithTimeout(time.Duration(m.conf.Timeout))
	if m.client, err = remote.Dial(m.conf.Endpoint, timeout); err != nil {
		return plugin.Hooks{}, err
	}
	if m.big, err = remote.Dial(m.conf.Endpoint, timeout, remote.WithMaxResponse(int64(m.conf.MaxSeries))); err != nil {
		return plugin.Hooks{}, err
	}
	m.host, m.sync = h, make(chan struct{}, 1)
	m.counts, m.changes, m.told = map[metadata.RepoID]api.Counts{}, map[changeKey]*signal.Signal{}, map[metadata.RepoID]uint64{}
	m.accepts, m.set = map[metadata.RepoID]api.Accepts{}, map[metadata.RepoID]uint64{}
	err = h.KV.View(func(b kv.Bucket) error {
		m.domain = string(b.Get(keyDomain))
		cb, err := b.Bucket(bucketCounts)
		if err != nil {
			return err
		}
		return cb.ForEach(nil, func(k, v []byte) error {
			var c kept
			if json.Unmarshal(v, &c) == nil {
				m.counts[string(k)], m.accepts[string(k)] = c.Counts, c.Accepts.OrNone()
			}
			return nil
		})
	})
	if err != nil {
		return plugin.Hooks{}, err
	}
	h.Go("repos", m.tellRepos)
	h.Go("follow", m.follow)
	return plugin.Hooks{Changed: m.changed, Tabs: m.tabs, Labels: m.labels, Settings: m.settings, Export: m.export}, nil
}

// export writes the thread it of repo, as v may see it, to w as an mbox
// (see api.PathMbox): its patches alone, as git am takes them, if it asks
// for them. A thread there is not is not the plugin's.
func (m *Mail) export(ctx context.Context, repo metadata.Repo, v access.Viewer, it address.Item, w io.Writer) error {
	if repo.Private {
		return plugin.ErrNotMine // mailed nothing
	}
	q := url.Values{"repo": {repo.Path}, "num": {strconv.Itoa(it.Num)}}
	if v.Admin {
		q.Set("admin", "1")
	}
	if it.Patch {
		q.Set("patch", "1")
	}
	err := m.client.Copy(ctx, api.PathMbox+"?"+q.Encode(), w)
	var status *remote.StatusError
	if errors.As(err, &status) {
		switch status.Status {
		case http.StatusNotFound:
			return plugin.ErrNotMine
		case http.StatusConflict, http.StatusUnprocessableEntity:
			return fmt.Errorf("%s:%d: %s", repo.Name, it.Num, status.Body)
		}
	}
	if errors.Is(err, remote.ErrUnavailable) {
		return errors.New("the mail daemon does not answer")
	}
	return err
}

// changed is told a repository changed: if the catalog's, the daemon is
// told the repositories again (made, renamed, deleted or made private);
// what is pushed is not the daemon's.
func (m *Mail) changed(_ context.Context, _ metadata.RepoID, what repos.Changes) {
	if !what.Has(repos.ChangedCatalog) {
		return
	}
	select {
	case m.sync <- struct{}{}:
	default:
	}
}

// tellRepos tells the daemon the repositories as they change, and every
// while, until ctx is done; while it does not answer, again and again,
// waiting longer each time.
func (m *Mail) tellRepos(ctx context.Context) error {
	var backoff time.Duration
	for {
		err := m.putRepos(ctx)
		wait := 10 * time.Minute
		if err != nil {
			backoff = min(max(2*backoff, time.Second), time.Minute)
			wait = backoff
			m.setUp(false)
		} else {
			backoff = 0
		}
		t := time.NewTimer(wait)
		select {
		case <-ctx.Done():
			t.Stop()
			return nil
		case <-m.sync:
		case <-t.C:
		}
		t.Stop()
	}
}

func (m *Mail) setUp(up bool) {
	m.mu.Lock()
	was := m.up
	m.up = up
	m.mu.Unlock()
	switch {
	case was && !up:
		m.host.Logger.Warn("sshtash-mail does not answer", "endpoint", m.conf.Endpoint)
	case !was && up:
		m.host.Logger.Info("sshtash-mail answers", "endpoint", m.conf.Endpoint)
		// What a tab could not read, it may now.
		m.mu.Lock()
		signals := slices.Collect(maps.Values(m.changes))
		m.mu.Unlock()
		for _, s := range signals {
			s.Notify()
		}
	}
}

// putRepos tells the daemon the repositories, and keeps the counts it
// answers.
func (m *Mail) putRepos(ctx context.Context) error {
	if err := m.client.Hello(ctx, api.Plugin, api.Protocol); err != nil {
		if errors.Is(err, remote.ErrVersion) {
			m.host.Logger.Error("sshtash-mail is of another version than sshtash", "error", err)
		}
		return err
	}
	list, err := m.host.Repos.List(ctx, metadata.ListOptions{OrderBy: metadata.OrderByName, Direction: metadata.DirAsc})
	if err != nil {
		return err
	}
	repos := make([]api.Repo, 0, len(list))
	for _, r := range list {
		repos = append(repos, api.Repo{ID: r.Path, Name: r.Name, Public: !r.Private})
	}
	m.mu.Lock()
	asked := m.events
	m.mu.Unlock()
	var out api.Repos
	if err := m.client.JSON(ctx, http.MethodPut, api.PathRepos, repos, &out); err != nil {
		return err
	}
	// It answers, and its tabs are told so before what it answered shows.
	m.setUp(true)
	m.mu.Lock()
	counts := newer(out.Counts, m.counts, m.told, asked)
	out.Counts = counts
	accepts := m.accepts
	if out.Accepts != nil {
		accepts = newer(out.Accepts, m.accepts, m.set, asked)
	}
	same := m.domain == out.Domain && maps.Equal(m.counts, counts) && maps.Equal(m.accepts, accepts)
	m.domain, m.counts, m.accepts = out.Domain, counts, accepts
	keep := m.kept()
	m.mu.Unlock()
	if !same {
		m.host.Relabel()
	}
	return m.host.KV.Update(func(b kv.Bucket) error {
		if err := b.Put(keyDomain, []byte(out.Domain)); err != nil {
			return err
		}
		cb, err := b.Bucket(bucketCounts)
		if err != nil {
			return err
		}
		var stale [][]byte
		if err := cb.ForEach(nil, func(k, _ []byte) error {
			if _, ok := out.Counts[string(k)]; !ok {
				stale = append(stale, append([]byte(nil), k...))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, k := range stale {
			if err := cb.Delete(k); err != nil {
				return err
			}
		}
		for id, k := range keep {
			raw, _ := json.Marshal(k)
			if err := cb.Put([]byte(id), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

// kept is what the KV is to keep of each repository; m.mu is held.
func (m *Mail) kept() map[metadata.RepoID]kept {
	out := make(map[metadata.RepoID]kept, len(m.counts))
	for id, c := range m.counts {
		out[id] = kept{Counts: c, Accepts: m.accepts[id]}
	}
	return out
}

// newer is what is listed, asked for as the asked'th event was followed,
// but for a repository's that has changed since, as told says: as now has
// it.
func newer[T any](listed, now map[metadata.RepoID]T, told map[metadata.RepoID]uint64, asked uint64) map[metadata.RepoID]T {
	out := make(map[metadata.RepoID]T, len(listed))
	for id, c := range listed {
		if told[id] > asked {
			c = now[id]
		}
		out[id] = c
	}
	return out
}

// follow follows the daemon's events: each repository's counts, and its
// tabs told to read again.
func (m *Mail) follow(ctx context.Context) error {
	return m.client.Follow(ctx, api.PathFeed, "", func(e remote.Event) (string, error) {
		ev, ok := decodeEvent(e.Data)
		if !ok {
			return e.Cursor, nil // not one this plugin knows: passed over
		}
		m.mu.Lock()
		m.events++
		m.counts[ev.Repo], m.told[ev.Repo] = ev.Counts, m.events
		k := kept{Counts: ev.Counts, Accepts: m.accepts[ev.Repo]}
		m.mu.Unlock()
		m.signal(ev.Repo, ev.Kind).Notify()
		m.host.Relabel()
		err := m.host.KV.Update(func(b kv.Bucket) error {
			cb, err := b.Bucket(bucketCounts)
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(k)
			return cb.Put([]byte(ev.Repo), raw)
		})
		if err != nil {
			m.host.Logger.Error("Could not keep the counts", "error", err)
		}
		return e.Cursor, nil
	})
}

// decodeEvent is the event raw is, if it is one.
func decodeEvent(raw []byte) (api.Event, bool) {
	var ev api.Event
	err := json.Unmarshal(raw, &ev)
	return ev, err == nil && ev.Repo != ""
}

// changeKey is a repository's threads of a kind.
type changeKey struct {
	repo metadata.RepoID
	kind api.Kind
}

// signal is what tells the repository id's tabs of kind that its threads
// of that kind changed: a thread's kind is its for good.
func (m *Mail) signal(id metadata.RepoID, kind api.Kind) *signal.Signal {
	m.mu.Lock()
	defer m.mu.Unlock()
	k := changeKey{id, kind}
	s, ok := m.changes[k]
	if !ok {
		s = &signal.Signal{}
		m.changes[k] = s
	}
	return s
}

// address is where the repository named name is mailed, "" while the
// daemon has not said its domain.
func (m *Mail) address(name string) string {
	m.mu.Lock()
	defer m.mu.Unlock()
	if m.domain == "" {
		return ""
	}
	return name + "@" + m.domain
}

// labels tags each public repository with its open issues and patches,
// and the admin's with what they have not read; and notes where it is
// mailed, if it takes anything new.
func (m *Mail) labels(_ context.Context, repos []metadata.Repo, v access.Viewer) map[metadata.RepoID]ext.Label {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[metadata.RepoID]ext.Label{}
	for _, r := range repos {
		if r.Private {
			continue
		}
		c := m.counts[r.Path]
		var parts []string
		if c.Issues > 0 {
			parts = append(parts, plural(c.Issues, "issue"))
		}
		if c.Patches > 0 {
			parts = append(parts, plural(c.Patches, "patch"))
		}
		if v.Admin && c.Unread > 0 {
			parts = append(parts, fmt.Sprintf("%d new", c.Unread))
		}
		l := ext.Label{Tag: strings.Join(parts, ", ")}
		if what := takes(m.accepts[r.Path]); m.domain != "" && what != "" {
			l.Note = what + " by mail: " + r.Name + "@" + m.domain
		}
		if l != (ext.Label{}) {
			out[r.Path] = l
		}
	}
	return out
}

func plural(n int, what string) string {
	if n == 1 {
		return "1 " + what
	}
	if strings.HasSuffix(what, "ch") {
		return fmt.Sprintf("%d %ses", n, what)
	}
	return fmt.Sprintf("%d %ss", n, what)
}

// takes is what a repository that accepts a takes, said: "" for nothing
// new.
func takes(a api.Accepts) string {
	switch a {
	case api.AcceptsAll:
		return "Issues and patches"
	case api.AcceptsIssues:
		return "Issues"
	}
	return ""
}

// accepted is what the repository id takes by mail, as last told.
func (m *Mail) accepted(id metadata.RepoID) api.Accepts {
	m.mu.Lock()
	defer m.mu.Unlock()
	return m.accepts[id].OrNone()
}

// choices are what a repository may take by mail, as the Manage tab
// switches between them.
var choices = []ext.Choice{
	{Value: string(api.AcceptsNone), Name: "Closed", Note: "Nothing new is taken by mail: replies to its issues and patches still are."},
	{Value: string(api.AcceptsIssues), Name: "Issues only", Note: "Issues are taken by mail, patches refused; replies always are."},
	{Value: string(api.AcceptsAll), Name: "Issues and patches", Note: "Issues and patches are taken by mail."},
}

// settings is what repo takes by mail, read from the daemon and set
// there: while it is public, mail that it does not take is refused.
func (m *Mail) settings(_ context.Context, repo metadata.Repo) []ext.Setting {
	id := repo.Path
	return []ext.Setting{{
		Name:    "Mail",
		Choices: choices,
		Get: func(ctx context.Context) (string, error) {
			var out api.RepoAccepts
			err := m.client.JSON(ctx, http.MethodGet, api.PathAccepts+"?"+url.Values{"repo": {id}}.Encode(), nil, &out)
			if err != nil {
				return "", fmt.Errorf("sshtash-mail did not answer: %w", err)
			}
			m.setAccepts(id, out.Accepts.OrNone())
			return string(out.Accepts.OrNone()), nil
		},
		Set: func(ctx context.Context, value string) error {
			req := api.RepoAccepts{Repo: id, Accepts: api.Accepts(value)}
			if err := m.client.JSON(ctx, http.MethodPost, api.PathAccepts, req, nil); err != nil {
				return fmt.Errorf("sshtash-mail did not answer: %w", err)
			}
			m.setAccepts(id, req.Accepts)
			return nil
		},
	}}
}

// setAccepts keeps what the repository id takes, as the daemon says, and
// relabels if it changed.
func (m *Mail) setAccepts(id metadata.RepoID, a api.Accepts) {
	m.mu.Lock()
	was, known := m.accepts[id]
	m.events++
	m.accepts[id], m.set[id] = a, m.events
	k := kept{Counts: m.counts[id], Accepts: a}
	m.mu.Unlock()
	if known && was == a {
		return
	}
	m.host.Relabel()
	err := m.host.KV.Update(func(b kv.Bucket) error {
		cb, err := b.Bucket(bucketCounts)
		if err != nil {
			return err
		}
		raw, _ := json.Marshal(k)
		return cb.Put([]byte(id), raw)
	})
	if err != nil {
		m.host.Logger.Error("Could not keep what a repository takes", "error", err)
	}
}
