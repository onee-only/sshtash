// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package mail is the mail plugin, as sshtash runs it: it tells its daemon,
// sshtash-mail, of the repositories, follows what the daemon takes, and
// shows a repository's issues and patches on its Issues and Patches tabs,
// numbered as one sequence. What is said is said by mail; the tabs read,
// and the admin opens, closes and hides.
package mail

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"maps"
	"net/http"
	"slices"
	"strings"
	"sync"
	"time"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/remote"
)

// Name is the plugin's.
const Name = "mail"

// Config is [plugins.mail].
type Config struct {
	// Endpoint is where sshtash-mail answers: its socket.
	Endpoint string `toml:"endpoint"`
	// Timeout is how long the daemon is given to answer.
	Timeout plugin.Duration `toml:"timeout"`
	// MaxSeries is how large a series' patches may be, to show.
	MaxSeries plugin.Size `toml:"max_series"`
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
	counts map[plugin.RepoID]api.Counts
	// changes tells each repository's tabs of its events, to read again.
	changes map[plugin.RepoID]*plugin.Signal
	// events counts the events followed, and told is each repository's
	// count as its last event was: newer counts than a list of them asked
	// for before it answers.
	events uint64
	told   map[plugin.RepoID]uint64

	behinds behinds // how far branches are past series' bases
	up      bool    // the daemon answered last
}

// New is the plugin, configured as defaults.
func New() plugin.Plugin {
	return &Mail{conf: Config{Timeout: plugin.Duration(10 * time.Second), MaxSeries: 32 << 20}}
}

func (m *Mail) Config() any { return &m.conf }

// The KV: the daemon's domain, and each repository's counts, for labels
// while the daemon does not answer.
var (
	keyDomain    = []byte("domain")
	bucketCounts = []byte("counts")
)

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
	m.counts, m.changes, m.told = map[plugin.RepoID]api.Counts{}, map[plugin.RepoID]*plugin.Signal{}, map[plugin.RepoID]uint64{}
	err = h.KV().View(func(b plugin.Bucket) error {
		m.domain = string(b.Get(keyDomain))
		cb, err := b.Bucket(bucketCounts)
		if err != nil {
			return err
		}
		return cb.ForEach(nil, func(k, v []byte) error {
			var c api.Counts
			if json.Unmarshal(v, &c) == nil {
				m.counts[string(k)] = c
			}
			return nil
		})
	})
	if err != nil {
		return plugin.Hooks{}, err
	}
	h.Go("repos", m.tellRepos)
	h.Go("follow", m.follow)
	return plugin.Hooks{Changed: m.changed, Tabs: m.tabs, Labels: m.labels}, nil
}

// changed is told a repository changed: if the catalog's, the daemon is
// told the repositories again (made, renamed, deleted or made private);
// what is pushed is not the daemon's.
func (m *Mail) changed(_ context.Context, _ plugin.RepoID, what plugin.Changes) {
	if !what.Has(plugin.ChangedCatalog) {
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
			m.setUp(true)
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
		m.host.Logger().Warn("sshtash-mail does not answer", "endpoint", m.conf.Endpoint)
	case !was && up:
		m.host.Logger().Info("sshtash-mail answers", "endpoint", m.conf.Endpoint)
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
			m.host.Logger().Error("sshtash-mail is of another version than sshtash", "error", err)
		}
		return err
	}
	list, err := m.host.Repos().List(ctx)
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
	m.mu.Lock()
	counts := newer(out.Counts, m.counts, m.told, asked)
	out.Counts = counts
	same := m.domain == out.Domain && maps.Equal(m.counts, counts)
	m.domain, m.counts = out.Domain, counts
	m.mu.Unlock()
	if !same {
		m.host.Relabel()
	}
	return m.host.KV().Update(func(b plugin.Bucket) error {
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
		for id, c := range out.Counts {
			raw, _ := json.Marshal(c)
			if err := cb.Put([]byte(id), raw); err != nil {
				return err
			}
		}
		return nil
	})
}

// newer is the counts listed, asked for as the asked'th event was
// followed, but for those of a repository whose event since, as told
// says, has: as now has them.
func newer(listed, now map[plugin.RepoID]api.Counts, told map[plugin.RepoID]uint64, asked uint64) map[plugin.RepoID]api.Counts {
	out := make(map[plugin.RepoID]api.Counts, len(listed))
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
		m.mu.Unlock()
		m.signal(ev.Repo).Notify()
		m.host.Relabel()
		err := m.host.KV().Update(func(b plugin.Bucket) error {
			cb, err := b.Bucket(bucketCounts)
			if err != nil {
				return err
			}
			raw, _ := json.Marshal(ev.Counts)
			return cb.Put([]byte(ev.Repo), raw)
		})
		if err != nil {
			m.host.Logger().Error("Could not keep the counts", "error", err)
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

// signal is what tells the repository id's tabs it changed.
func (m *Mail) signal(id plugin.RepoID) *plugin.Signal {
	m.mu.Lock()
	defer m.mu.Unlock()
	s, ok := m.changes[id]
	if !ok {
		s = &plugin.Signal{}
		m.changes[id] = s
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
// mailed.
func (m *Mail) labels(_ context.Context, repos []plugin.Repo, v plugin.Viewer) map[plugin.RepoID]plugin.Label {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[plugin.RepoID]plugin.Label{}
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
		l := plugin.Label{Tag: strings.Join(parts, ", ")}
		if m.domain != "" {
			l.Note = "Issues and patches by mail: " + r.Name + "@" + m.domain
		}
		if l != (plugin.Label{}) {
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
