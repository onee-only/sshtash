// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/emersion/go-smtp"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
)

// refused gives the daemon raw, to the addresses to, as deliver does, and
// is the SMTP error it refuses it with: nil if it takes it.
func (f *fixture) refused(raw []byte, to ...string) *smtp.SMTPError {
	f.t.Helper()
	env := envelope{MailFrom: "sender@example.org", Helo: "mx.example.org"}
	for _, addr := range to {
		r, err := f.d.recipient(addr)
		if err != nil {
			f.t.Fatalf("%s: %v", addr, err)
		}
		env.Rcpts = append(env.Rcpts, r)
	}
	err := f.d.ingest(f.t.Context(), env, raw)
	var se *smtp.SMTPError
	if err != nil && !errors.As(err, &se) {
		f.t.Fatal(err)
	}
	return se
}

// kept is how many messages the daemon has kept.
func (f *fixture) kept() int {
	n := 0
	_ = filepath.WalkDir(filepath.Join(f.d.conf.Data, "raw"), func(_ string, e os.DirEntry, err error) error {
		if err == nil && !e.IsDir() {
			n++
		}
		return nil
	})
	return n
}

// TestAccepts checks a repository takes nothing new until it is said to,
// issues alone or patches too, refusing the rest as it is sent and keeping
// none of it; that replies to its threads, new versions of its series and
// the admin's mail it takes whatever it takes; and that what it takes is
// read and set, and listed with the repositories.
func TestAccepts(t *testing.T) {
	f := newFixture(t, nil)
	var got api.RepoAccepts
	f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-new", Name: "new", Public: true})
	if code := f.call(http.MethodGet, api.PathAccepts+"?repo=id-new", nil, &got); code != http.StatusOK || got.Accepts != api.AcceptsNone {
		t.Errorf("a new repository: %d %+v", code, got)
	}
	if out := f.repos(api.Repo{ID: "id-proj", Name: "proj", Public: true}, api.Repo{ID: "id-new", Name: "new", Public: true}); out.Accepts["id-proj"] != api.AcceptsAll || out.Accepts["id-new"] != api.AcceptsNone {
		t.Errorf("listed %+v", out.Accepts)
	}
	for _, c := range []struct {
		method, path string
		in           any
		want         int
	}{
		{http.MethodGet, api.PathAccepts + "?repo=nope", nil, http.StatusNotFound},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "nope", Accepts: api.AcceptsAll}, http.StatusNotFound},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "id-proj", Accepts: "some"}, http.StatusBadRequest},
		{http.MethodPost, api.PathAccepts, api.RepoAccepts{Repo: "id-proj"}, http.StatusBadRequest},
	} {
		if code := f.call(c.method, c.path, c.in, nil); code != c.want {
			t.Errorf("%s %s %+v: %d, want %d", c.method, c.path, c.in, code, c.want)
		}
	}

	// An issue and a series, while proj takes all.
	bob := "Bob <bob@example.org>"
	f.deliver(f.mail("A <a@example.org>", "One", "Message-ID: <o@example.org>\n", "x\n"), "proj@forge.example")
	f.deliver(f.mail(bob, "[PATCH] one", "Message-ID: <p1@example.org>\n", patchBody("First.")), "proj@forge.example")

	f.accepts("id-proj", api.AcceptsNone)
	kept := f.kept()
	for what, raw := range map[string][]byte{
		"an issue":           f.mail("C <c@example.org>", "Two", "Message-ID: <c1@example.org>\n", "y\n"),
		"a patch":            f.mail(bob, "[PATCH] other", "Message-ID: <p9@example.org>\n", patchBody("Other.")),
		"a reply to nothing": f.mail("C <c@example.org>", "Re: Gone", "Message-ID: <c2@example.org>\nIn-Reply-To: <none@example.org>\n", "y\n"),
	} {
		if se := f.refused(raw, "proj@forge.example"); se == nil || se.Code != 550 || !strings.Contains(se.Message, "proj takes no new issues or patches") {
			t.Errorf("%s, taking nothing: %v", what, se)
		}
	}
	if f.kept() != kept {
		t.Errorf("kept %d messages refused", f.kept()-kept)
	}
	for what, c := range map[string]struct {
		raw []byte
		to  string
	}{
		"a reply":            {f.mail("C <c@example.org>", "Re: One", "Message-ID: <c3@example.org>\nIn-Reply-To: <o@example.org>\n", "y\n"), "proj@forge.example"},
		"a reply to its own": {f.mail("C <c@example.org>", "Re: One", "Message-ID: <c4@example.org>\n", "y\n"), "proj+1@forge.example"},
		"a new version":      {f.mail(bob, "[PATCH v2] one", "Message-ID: <p2@example.org>\n", patchBody("First, again.")), "proj@forge.example"},
		"the admin's":        {f.mail("Admin <admin@example.org>", "Three", "Message-ID: <ad@example.org>\n", "z\n"), "proj@forge.example"},
		"an unsubscribe":     {f.mail("C <c@example.org>", "unsubscribe", "", ""), "proj+1+unsubscribe@forge.example"},
	} {
		if se := f.refused(c.raw, c.to); se != nil {
			t.Errorf("%s, taking nothing: %v", what, se)
		}
	}
	if l := f.list(api.Patch, true); len(l) != 1 || l[0].Versions != 2 {
		t.Errorf("patches %+v", l)
	}
	if l := f.list(api.Issue, true); len(l) != 2 || l[0].Title != "Three" || l[1].Comments != 2 {
		t.Errorf("issues %+v", l)
	}

	f.accepts("id-proj", api.AcceptsIssues)
	if se := f.refused(f.mail("C <c@example.org>", "Four", "Message-ID: <c5@example.org>\n", "y\n"), "proj@forge.example"); se != nil {
		t.Errorf("an issue, taking issues: %v", se)
	}
	if se := f.refused(f.mail(bob, "[PATCH] other", "Message-ID: <p8@example.org>\n", patchBody("Other.")), "proj@forge.example"); se == nil || !strings.Contains(se.Message, "proj takes issues by mail, not patches") {
		t.Errorf("a patch, taking issues: %v", se)
	}
	if se := f.refused(f.mail(bob, "[PATCH v3] one", "Message-ID: <p3@example.org>\nIn-Reply-To: <p2@example.org>\n", patchBody("First, at last.")), "proj@forge.example"); se != nil {
		t.Errorf("a new version, taking issues: %v", se)
	}

	// To two repositories, one taking it: taken there alone.
	f.accepts("id-new", api.AcceptsAll)
	if se := f.refused(f.mail(bob, "[PATCH] both", "Message-ID: <p7@example.org>\n", patchBody("Both.")), "proj@forge.example", "new@forge.example"); se != nil {
		t.Errorf("to both: %v", se)
	}
	var in api.Threads
	f.call(http.MethodGet, api.PathThreads+"?repo=id-new&kind=patch", nil, &in)
	if len(in.Items) != 1 || len(f.list(api.Patch, true)) != 1 {
		t.Errorf("new has %+v, proj %+v", in, f.list(api.Patch, true))
	}
}
