// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"slices"
	"strconv"
	"unicode/utf8"

	bolt "go.etcd.io/bbolt"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/message"
	"github.com/onee-only/sshtash/internal/plugin/utils/remote"
)

// maxRequest is how large a request sshtash sends may be.
const maxRequest = 4 << 20

// Handler is what the daemon answers sshtash (see package api).
func (d *Daemon) Handler() http.Handler {
	mux := http.NewServeMux()
	mux.Handle("GET "+remote.HelloPath, remote.HelloHandler(api.Plugin, api.Protocol))
	mux.Handle("GET "+api.PathFeed, d.feed.Handler())
	mux.HandleFunc("PUT "+api.PathRepos, d.putRepos)
	mux.HandleFunc("GET "+api.PathThreads, d.getThreads)
	mux.HandleFunc("GET "+api.PathThread, d.getThread)
	mux.HandleFunc("GET "+api.PathMessage, d.getMessage)
	mux.HandleFunc("GET "+api.PathVersion, d.getVersion)
	mux.HandleFunc("GET "+api.PathMbox, d.getMbox)
	mux.HandleFunc("POST "+api.PathState, d.postState)
	mux.HandleFunc("POST "+api.PathHide, d.postHide)
	mux.HandleFunc("POST "+api.PathRead, d.postRead)
	mux.HandleFunc("GET "+api.PathAccepts, d.getAccepts)
	mux.HandleFunc("POST "+api.PathAccepts, d.postAccepts)
	return mux
}

// errNotFound is a thread, or repository, that is not there for whoever
// asks.
var errNotFound = errors.New("not found")

func reply(w http.ResponseWriter, v any, err error) {
	switch {
	case errors.Is(err, errNotFound):
		http.Error(w, err.Error(), http.StatusNotFound)
	case err != nil:
		http.Error(w, err.Error(), http.StatusInternalServerError)
	default:
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(v)
	}
}

func decode(w http.ResponseWriter, r *http.Request, v any) bool {
	if err := json.NewDecoder(io.LimitReader(r.Body, maxRequest)).Decode(v); err != nil {
		http.Error(w, "the request: "+err.Error(), http.StatusBadRequest)
		return false
	}
	return true
}

// asked is the repository, thread number and viewer a request asks of.
type asked struct {
	repo  string
	num   int
	admin bool
}

func ask(r *http.Request) asked {
	q := r.URL.Query()
	n, _ := strconv.Atoi(q.Get("num"))
	return asked{repo: q.Get("repo"), num: n, admin: q.Get("admin") == "1"}
}

// putRepos takes the repositories sshtash has: those it does not have now
// are gone, their mail kept.
func (d *Daemon) putRepos(w http.ResponseWriter, r *http.Request) {
	var repos []api.Repo
	if !decode(w, r, &repos) {
		return
	}
	out := api.Repos{Domain: d.conf.Domain, Counts: map[string]api.Counts{}, Accepts: map[string]api.Accepts{}}
	err := d.store.db.Update(func(tx *bolt.Tx) error {
		b := tx.Bucket(bucketRepos)
		have := map[string]api.Repo{}
		for _, rp := range repos {
			have[rp.ID] = rp
		}
		var gone []string
		if err := b.ForEach(func(k, _ []byte) error {
			if _, ok := have[string(k)]; !ok {
				gone = append(gone, string(k))
			}
			return nil
		}); err != nil {
			return err
		}
		for _, id := range gone {
			rec, _, err := getRepo(tx, id)
			if err != nil {
				return err
			}
			if !rec.Gone {
				rec.Gone = true
				if err := putJSON(b, []byte(id), rec); err != nil {
					return err
				}
			}
		}
		for _, rp := range repos {
			rec, _, err := getRepo(tx, rp.ID)
			if err != nil {
				return err
			}
			rec.Name, rec.Public, rec.Gone = rp.Name, rp.Public, false
			if rec.Counts == nil {
				c, err := counts(tx, rp.ID)
				if err != nil {
					return err
				}
				rec.Counts = &c
			}
			if err := putJSON(b, []byte(rp.ID), rec); err != nil {
				return err
			}
			if rp.Public {
				out.Counts[rp.ID] = *rec.Counts
				out.Accepts[rp.ID] = rec.Accepts.OrNone()
			}
		}
		return indexNames(tx)
	})
	reply(w, out, err)
}

// publicRepo is the repository id, if it is there and public.
func publicRepo(tx *bolt.Tx, id string) (repoRec, error) {
	rec, ok, err := getRepo(tx, id)
	switch {
	case err != nil:
		return repoRec{}, err
	case !ok || rec.Gone || !rec.Public:
		return repoRec{}, errNotFound
	}
	return rec, nil
}

// visible is the thread q asks for, if the viewer may see it.
func visible(tx *bolt.Tx, q asked) (repoRec, *threadRec, error) {
	rec, err := publicRepo(tx, q.repo)
	if err != nil {
		return repoRec{}, nil, err
	}
	t, ok, err := getThread(tx, q.repo, q.num)
	switch {
	case err != nil:
		return repoRec{}, nil, err
	case !ok || (t.Hidden != "" && !q.admin):
		return repoRec{}, nil, errNotFound
	}
	return rec, t, nil
}

func (d *Daemon) getThreads(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	p := r.URL.Query()
	kind, state := api.Kind(p.Get("kind")), api.State(p.Get("state"))
	hidden := q.admin && p.Get("hidden") == "1"
	before, _ := strconv.Atoi(p.Get("before"))
	limit, _ := strconv.Atoi(p.Get("limit"))
	out := api.Threads{Items: []api.Summary{}}
	err := d.store.db.View(func(tx *bolt.Tx) error {
		if _, err := publicRepo(tx, q.repo); err != nil {
			return err
		}
		err := forSummaries(tx, q.repo, before, func(s api.Summary) error {
			if (kind != "" && s.Kind != kind) || (state != "" && s.State != state) || (s.Hidden != "" && !hidden) {
				return nil
			}
			if limit > 0 && len(out.Items) == limit {
				out.More = true
				return errFound
			}
			if !q.admin {
				s.Unread = false
			}
			out.Items = append(out.Items, s)
			return nil
		})
		if errors.Is(err, errFound) {
			return nil
		}
		return err
	})
	reply(w, out, err)
}

// A page of a thread's messages is at most threadPage of them, and at most
// threadBudget bytes of JSON, but always one; a message's text is cut at
// shownText bytes on it, the whole read from PathMessage. Cut so, a page
// is well under a megabyte, however its texts escape.
const (
	threadPage   = 50
	threadBudget = 512 << 10
	shownText    = 32 << 10
)

func (d *Daemon) getThread(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	after := r.URL.Query().Get("after")
	var rec repoRec
	var t *threadRec
	err := d.store.db.View(func(tx *bolt.Tx) (err error) {
		rec, t, err = visible(tx, q)
		return err
	})
	if err != nil {
		reply(w, nil, err)
		return
	}
	from := 0
	if after != "" {
		i := slices.IndexFunc(t.Messages, func(m msgRef) bool { return m.Hash == after })
		if i < 0 {
			reply(w, nil, fmt.Errorf("%w: no message %s", errNotFound, after))
			return
		}
		from = i + 1
	}
	out := api.Thread{Summary: t.Summary, Address: d.addr(rec.Name, t.Num, ""), Messages: []api.Message{}}
	if !q.admin {
		out.Unread = false
	}
	for _, v := range t.Series {
		out.Versions = append(out.Versions, v.Version)
	}
	size := 0
	for _, ref := range t.Messages[from:] {
		if ref.Hidden != "" && !q.admin {
			continue
		}
		if len(out.Messages) == threadPage {
			out.More = true
			break
		}
		msg := d.message(ref)
		if len(msg.Text) > shownText {
			msg.Text, msg.Truncated = cut(msg.Text, shownText), true
		}
		n := encodedSize(msg)
		if len(out.Messages) > 0 && size+n > threadBudget {
			out.More = true
			break
		}
		size += n
		out.Messages = append(out.Messages, msg)
	}
	reply(w, out, nil)
}

// getMessage is a message of a thread, its whole text.
func (d *Daemon) getMessage(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	id := r.URL.Query().Get("id")
	var t *threadRec
	err := d.store.db.View(func(tx *bolt.Tx) (err error) {
		_, t, err = visible(tx, q)
		return err
	})
	if err != nil {
		reply(w, nil, err)
		return
	}
	i := slices.IndexFunc(t.Messages, func(m msgRef) bool { return m.Hash == id })
	if i < 0 || (t.Messages[i].Hidden != "" && !q.admin) {
		reply(w, nil, fmt.Errorf("%w: no message %s", errNotFound, id))
		return
	}
	reply(w, d.message(t.Messages[i]), nil)
}

// message is the message ref, its text read: none if it cannot be.
func (d *Daemon) message(ref msgRef) api.Message {
	msg := api.Message{
		ID: ref.Hash, Kind: ref.Kind, From: ref.From, Date: ref.Date, Subject: ref.Subject,
		Verified: ref.Verified, Admin: ref.Admin, Hidden: ref.Hidden, Version: ref.Version, Index: ref.Index,
	}
	if raw, err := d.store.read("raw", ref.Hash); err == nil {
		if m, err := message.Parse(raw); err == nil {
			msg.Text = m.Text
			if ref.Kind == api.PatchMessage && m.Patch != nil {
				msg.Text = m.Patch.Message // its diff is the series'
			}
		}
	}
	return msg
}

// cut is s cut to at most n bytes, at a rune's start.
func cut(s string, n int) string {
	if len(s) <= n {
		return s
	}
	for n > 0 && !utf8.RuneStart(s[n]) {
		n--
	}
	return s[:n]
}

// encodedSize is how many bytes v is as JSON.
func encodedSize(v any) int {
	b, err := json.Marshal(v)
	if err != nil {
		return 0
	}
	return len(b)
}

func (d *Daemon) getVersion(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	n, _ := strconv.Atoi(r.URL.Query().Get("version"))
	var t *threadRec
	err := d.store.db.View(func(tx *bolt.Tx) (err error) {
		_, t, err = visible(tx, q)
		return err
	})
	if err != nil {
		reply(w, nil, err)
		return
	}
	i := slices.IndexFunc(t.Series, func(v versionRec) bool { return v.N == n })
	if i < 0 {
		reply(w, nil, fmt.Errorf("%w: no version %d", errNotFound, n))
		return
	}
	v := t.Series[i]
	out := api.Series{Version: v.Version, Patches: []api.SeriesPatch{}}
	for idx, hash := range v.Patches {
		if hash == "" {
			continue
		}
		i := slices.IndexFunc(t.Messages, func(m msgRef) bool { return m.Hash == hash })
		if i < 0 || (t.Messages[i].Hidden != "" && !q.admin) {
			continue
		}
		raw, err := d.store.read("raw", hash)
		if err != nil {
			reply(w, nil, err)
			return
		}
		m, err := message.Parse(raw)
		if err != nil || m.Patch == nil {
			continue
		}
		out.Patches = append(out.Patches, api.SeriesPatch{
			Index: idx + 1, Title: m.Title, Author: m.Patch.Author, Date: m.Patch.Date,
			Message: m.Patch.Message, Diff: m.Patch.Diff,
		})
	}
	reply(w, out, nil)
}

func (d *Daemon) postState(w http.ResponseWriter, r *http.Request) {
	var req api.StateRequest
	if !decode(w, r, &req) {
		return
	}
	if req.State != api.Open && req.State != api.Closed {
		http.Error(w, "state is open or closed", http.StatusBadRequest)
		return
	}
	d.change(w, asked{repo: req.Repo, num: req.Num, admin: true}, api.Changed, func(tx *bolt.Tx, rec repoRec, t *threadRec) error {
		if t.State == req.State {
			return nil
		}
		t.State = req.State
		if d.conf.Send == nil || t.Hidden != "" || len(t.Subscribers) == 0 {
			return nil
		}
		what := map[api.State]string{api.Open: "reopened", api.Closed: "closed"}[req.State]
		l := letterOf(req.Repo, rec.Name, t, t.Subscribers)
		l.Text, l.Addr = fmt.Sprintf("#%d was %s.\n", t.Num, what), d.addr(rec.Name, t.Num, "")
		return d.queueLetter(tx, l, d.now())
	})
}

func (d *Daemon) postHide(w http.ResponseWriter, r *http.Request) {
	var req api.HideRequest
	if !decode(w, r, &req) {
		return
	}
	if req.Hidden != "" && req.Hidden != api.Unwanted && req.Hidden != api.Spam {
		http.Error(w, "hidden is unwanted, spam, or nothing", http.StatusBadRequest)
		return
	}
	d.change(w, asked{repo: req.Repo, num: req.Num, admin: true}, api.Hid, func(tx *bolt.Tx, _ repoRec, t *threadRec) error {
		from, verified := t.Author.Addr, t.Verified
		if req.Message == "" {
			t.Hidden = req.Hidden
		} else {
			i := slices.IndexFunc(t.Messages, func(m msgRef) bool { return m.Hash == req.Message })
			if i < 0 {
				return fmt.Errorf("%w: no such message", errNotFound)
			}
			t.Messages[i].Hidden = req.Hidden
			from, verified = t.Messages[i].From.Addr, t.Messages[i].Verified
		}
		if d.conf.isAdmin(from) || !verified {
			// The admin is not blocked; nor is whoever a message not
			// verified says it is from, which anyone may say.
			return nil
		}
		s, err := getSender(tx, from)
		if err != nil {
			return err
		}
		switch req.Hidden {
		case api.Spam:
			s.Blocked = true
		case "":
			s.Blocked = false
		default:
			return nil
		}
		return putSender(tx, from, s)
	})
}

func (d *Daemon) postRead(w http.ResponseWriter, r *http.Request) {
	var req api.ReadRequest
	if !decode(w, r, &req) {
		return
	}
	d.change(w, asked{repo: req.Repo, num: req.Num, admin: true}, api.Read, func(_ *bolt.Tx, _ repoRec, t *threadRec) error {
		t.Unread = false
		return nil
	})
}

// getAccepts answers what a repository takes by mail, public or not.
func (d *Daemon) getAccepts(w http.ResponseWriter, r *http.Request) {
	q := ask(r)
	out := api.RepoAccepts{Repo: q.repo}
	err := d.store.db.View(func(tx *bolt.Tx) error {
		rec, err := knownRepo(tx, q.repo)
		out.Accepts = rec.Accepts.OrNone()
		return err
	})
	reply(w, out, err)
}

// postAccepts sets what a repository takes by mail, public or not: taken
// while it is public.
func (d *Daemon) postAccepts(w http.ResponseWriter, r *http.Request) {
	var req api.RepoAccepts
	if !decode(w, r, &req) {
		return
	}
	if !req.Accepts.Known() {
		http.Error(w, fmt.Sprintf("the request: %q is not what a repository may take", req.Accepts), http.StatusBadRequest)
		return
	}
	err := d.store.db.Update(func(tx *bolt.Tx) error {
		rec, err := knownRepo(tx, req.Repo)
		if err != nil {
			return err
		}
		rec.Accepts = req.Accepts
		return putJSON(tx.Bucket(bucketRepos), []byte(req.Repo), rec)
	})
	if err == nil {
		d.log.Info("Accepts", "repo", req.Repo, "accepts", req.Accepts)
	}
	reply(w, req, err)
}

// knownRepo is the repository id, if it is there, public or not.
func knownRepo(tx *bolt.Tx, id string) (repoRec, error) {
	rec, ok, err := getRepo(tx, id)
	switch {
	case err != nil:
		return repoRec{}, err
	case !ok || rec.Gone:
		return repoRec{}, errNotFound
	}
	return rec, nil
}

// change changes the thread q asks for, as fn does, and tells the feed it
// did, as the event name.
func (d *Daemon) change(w http.ResponseWriter, q asked, name string, fn func(*bolt.Tx, repoRec, *threadRec) error) {
	var ev *api.Event
	var out api.Summary
	err := d.store.db.Update(func(tx *bolt.Tx) error {
		rec, t, err := visible(tx, q)
		if err != nil {
			return err
		}
		if err := fn(tx, rec, t); err != nil {
			return err
		}
		if err := putThread(tx, q.repo, t); err != nil {
			return err
		}
		out = t.Summary
		ev, err = d.event(tx, q.repo, t, name)
		return err
	})
	if err == nil {
		d.publish(*ev)
		d.wakeOutbox()
	}
	reply(w, out, err)
}
