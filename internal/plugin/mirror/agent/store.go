// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"bytes"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"fmt"
	"slices"
	"strings"
	"time"

	"github.com/onee-only/sshtash/internal/frontend/utils/signal"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/kv"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/units"
)

// What the plugin keeps, in its KV, by repository id (which a rename
// leaves): a repository's pull mirror, the one it is a mirror of, and its
// push mirrors, those it is mirrored to; how each last synced; and the ssh
// hosts met that are not trusted yet. The parts of a key are apart by sep,
// which no id has.
const sep = "\x00"

func key(parts ...string) []byte { return []byte(strings.Join(parts, sep)) }

// Pull is the remote a repository is a mirror of: it is fetched from, and
// not pushed to.
type Pull struct {
	URL        string `json:"url"`
	Credential string `json:"credential,omitempty"` // "" for none
	// Interval is how often this mirror is fetched; 0 takes the plugin's.
	Interval units.Duration `json:"interval,omitempty"`
}

// Push is a remote a repository is mirrored to: it is pushed to as the
// repository changes.
type Push struct {
	ID         string `json:"id"`
	URL        string `json:"url"`
	Credential string `json:"credential,omitempty"`
	// Keep leaves the remote's refs that have moved elsewhere, and those
	// the repository does not have; else they are forced, and deleted, as
	// git push --mirror does.
	Keep bool `json:"keep,omitempty"`
}

// State is how a mirror last synced.
type State struct {
	LastTry  time.Time `json:"last_try"`
	LastOK   time.Time `json:"last_ok"`
	Err      string    `json:"err,omitempty"`     // the last try's, "" if it went
	Note     string    `json:"note,omitempty"`    // of a try that went, but did little
	Unknown  string    `json:"unknown,omitempty"` // the ssh host met that is not trusted
	Failures int       `json:"failures,omitempty"`
	NextTry  time.Time `json:"next_try"`
	// Pushed is the refs a push mirror was last brought to, all of them
	// taken: it is not pushed again until they change.
	Pushed string `json:"pushed,omitempty"`
	// Refs is the last try's refs: those that changed, or were not taken.
	Refs []git.RefResult `json:"refs,omitempty"`
}

// failing reports whether the last try failed, or left refs.
func (s State) failing() bool {
	return s.Err != "" || slices.ContainsFunc(s.Refs, func(r git.RefResult) bool { return r.Err != "" })
}

// Pending is an ssh host met, not trusted yet.
type Pending struct {
	Host        string    `json:"host"`
	Fingerprint string    `json:"fingerprint"`
	Line        string    `json:"line"` // the known_hosts line that trusts it
	Seen        time.Time `json:"seen"`
}

// job is a mirror to sync: a repository's pull mirror, or one of its push
// mirrors (Push, its ID).
type job struct {
	id   metadata.RepoID
	push string // "" for the pull mirror
}

func (j job) stateKey() []byte {
	if j.push == "" {
		return key("state", "pull", j.id)
	}
	return key("state", "push", j.id, j.push)
}

// store is what the plugin keeps.
type store struct {
	kv kv.KV
	// changed tells the tabs the store changed, as it does; relabel the
	// screens that the labels did (see Mirror.labels), as the pull
	// mirrors do.
	changed *signal.Signal
	relabel func()
}

func newStore(kv kv.KV, relabel func()) store {
	return store{kv: kv, changed: &signal.Signal{}, relabel: relabel}
}

// updateLabels changes the store as update does, and tells the screens
// the labels changed.
func (s store) updateLabels(fn func(b kv.Bucket) error) error {
	err := s.update(fn)
	if err == nil {
		s.relabel()
	}
	return err
}

// update changes the store, as kv.Update does, and tells the tabs if it
// did.
func (s store) update(fn func(b kv.Bucket) error) error {
	err := s.kv.Update(fn)
	if err == nil {
		s.changed.Notify()
	}
	return err
}

func get[T any](b kv.Bucket, k []byte) (T, bool, error) {
	var v T
	raw := b.Get(k)
	if raw == nil {
		return v, false, nil
	}
	return v, true, json.Unmarshal(raw, &v)
}

func put(b kv.Bucket, k []byte, v any) error {
	raw, err := json.Marshal(v)
	if err != nil {
		return err
	}
	return b.Put(k, raw)
}

// each calls fn with the values of the keys starting with prefix.
func each[T any](b kv.Bucket, prefix []byte, fn func(k []byte, v T) error) error {
	return b.ForEach(prefix, func(k, raw []byte) error {
		var v T
		if err := json.Unmarshal(raw, &v); err != nil {
			return err
		}
		return fn(k, v)
	})
}

// Mirrors is a repository's mirrors, and how each last synced.
type Mirrors struct {
	Pull      *Pull
	PullState State
	Pushes    []Push // in the order they were added
	States    map[string]State
}

func (s store) mirrors(id metadata.RepoID) (Mirrors, error) {
	m := Mirrors{States: map[string]State{}}
	err := s.kv.View(func(b kv.Bucket) error {
		pull, ok, err := get[Pull](b, key("pull", id))
		if err != nil {
			return err
		}
		if ok {
			m.Pull = &pull
			if m.PullState, _, err = get[State](b, job{id: id}.stateKey()); err != nil {
				return err
			}
		}
		if err := each(b, key("push", id, ""), func(_ []byte, p Push) error {
			m.Pushes = append(m.Pushes, p)
			return nil
		}); err != nil {
			return err
		}
		return each(b, key("state", "push", id, ""), func(k []byte, st State) error {
			m.States[string(k[bytes.LastIndex(k, []byte(sep))+1:])] = st
			return nil
		})
	})
	slices.SortStableFunc(m.Pushes, func(a, b Push) int { return strings.Compare(a.ID, b.ID) })
	return m, err
}

// pulls is what the repositories ids are mirrors of, of those that are.
func (s store) pulls(ids []metadata.RepoID) (map[metadata.RepoID]Pull, error) {
	out := map[metadata.RepoID]Pull{}
	err := s.kv.View(func(b kv.Bucket) error {
		for _, id := range ids {
			p, ok, err := get[Pull](b, key("pull", id))
			if err != nil {
				return err
			}
			if ok {
				out[id] = p
			}
		}
		return nil
	})
	return out, err
}

// setPull makes the repository a mirror of p, as if it had never synced.
func (s store) setPull(id metadata.RepoID, p Pull) error {
	return s.updateLabels(func(b kv.Bucket) error {
		if err := b.Delete(job{id: id}.stateKey()); err != nil {
			return err
		}
		return put(b, key("pull", id), p)
	})
}

func (s store) removePull(id metadata.RepoID) error {
	return s.updateLabels(func(b kv.Bucket) error {
		if err := b.Delete(job{id: id}.stateKey()); err != nil {
			return err
		}
		return b.Delete(key("pull", id))
	})
}

// addPush adds a push mirror, and returns it, with its ID: they sort in the
// order they were added.
func (s store) addPush(id metadata.RepoID, p Push, now time.Time) (Push, error) {
	var r [4]byte
	_, _ = rand.Read(r[:])
	p.ID = fmt.Sprintf("%016x", now.UnixNano()) + hex.EncodeToString(r[:])
	return p, s.update(func(b kv.Bucket) error { return put(b, key("push", id, p.ID), p) })
}

func (s store) removePush(id metadata.RepoID, push string) error {
	return s.update(func(b kv.Bucket) error {
		if err := b.Delete(job{id: id, push: push}.stateKey()); err != nil {
			return err
		}
		return b.Delete(key("push", id, push))
	})
}

func (s store) state(j job) (State, error) {
	var st State
	err := s.kv.View(func(b kv.Bucket) error {
		var err error
		st, _, err = get[State](b, j.stateKey())
		return err
	})
	return st, err
}

// setState records st, if the mirror is still there.
func (s store) setState(j job, st State) error {
	return s.update(func(b kv.Bucket) error {
		k := key("pull", j.id)
		if j.push != "" {
			k = key("push", j.id, j.push)
		}
		if b.Get(k) == nil {
			return nil // removed as it synced
		}
		return put(b, j.stateKey(), st)
	})
}

// forget removes what is kept of the repository id, deleted.
func (s store) forget(id metadata.RepoID) error {
	return s.updateLabels(func(b kv.Bucket) error {
		var keys [][]byte
		for _, prefix := range [][]byte{key("pull", id), key("push", id, ""), key("state", "pull", id), key("state", "push", id, "")} {
			if err := b.ForEach(prefix, func(k, _ []byte) error {
				// "pull"+sep+id is a prefix of a longer id's key too.
				if bytes.Equal(k, prefix) || bytes.HasSuffix(prefix, []byte(sep)) {
					keys = append(keys, bytes.Clone(k))
				}
				return nil
			}); err != nil {
				return err
			}
		}
		for _, k := range keys {
			if err := b.Delete(k); err != nil {
				return err
			}
		}
		return nil
	})
}

// jobs is every mirror kept, and how it last synced.
func (s store) jobs() (map[job]State, error) {
	out := map[job]State{}
	err := s.kv.View(func(b kv.Bucket) error {
		if err := each(b, key("pull", ""), func(k []byte, _ Pull) error {
			j := job{id: string(k[len("pull"+sep):])}
			st, _, err := get[State](b, j.stateKey())
			out[j] = st
			return err
		}); err != nil {
			return err
		}
		return each(b, key("push", ""), func(k []byte, p Push) error {
			rest := strings.TrimPrefix(string(k), "push"+sep)
			j := job{id: strings.TrimSuffix(rest, sep+p.ID), push: p.ID}
			st, _, err := get[State](b, j.stateKey())
			out[j] = st
			return err
		})
	})
	return out, err
}

func (s store) pending() ([]Pending, error) {
	var out []Pending
	err := s.kv.View(func(b kv.Bucket) error {
		return each(b, key("host", ""), func(_ []byte, p Pending) error { out = append(out, p); return nil })
	})
	return out, err
}

func (s store) setPending(p Pending) error {
	return s.update(func(b kv.Bucket) error { return put(b, key("host", p.Host), p) })
}

func (s store) removePending(host string) error {
	return s.update(func(b kv.Bucket) error { return b.Delete(key("host", host)) })
}
