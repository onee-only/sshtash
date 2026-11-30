// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package daemon

import (
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// mbox asks the daemon for thread num as an mbox: its answer's status and
// body.
func (f *fixture) mbox(num string, admin, patch bool) (int, string) {
	f.t.Helper()
	q := url.Values{"repo": {"id-proj"}, "num": {num}}
	if admin {
		q.Set("admin", "1")
	}
	if patch {
		q.Set("patch", "1")
	}
	rec := httptest.NewRecorder()
	f.d.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, api.PathMbox+"?"+q.Encode(), nil))
	return rec.Code, rec.Body.String()
}

// TestMbox checks a thread is written as an mbox, every message as it
// came, but for the fields of how it came and to whom, and lines that
// could be taken for a message's start quoted (mboxrd); and its patches
// alone, its latest version's, no line quoted, as git am applies them,
// told nothing.
func TestMbox(t *testing.T) {
	f := newFixture(t, nil)
	bob := "Bob <bob@example.org>"
	f.deliver(f.mail(bob, "[PATCH 0/2] Two things", "Message-ID: <s0@example.org>\nCc: carol@example.org\n", "A cover.\n"), "proj@forge.example")
	f.deliver(f.mail(bob, "[PATCH 1/2] one", "Message-ID: <s1@example.org>\nIn-Reply-To: <s0@example.org>\n", patchBody("First.")), "proj@forge.example")
	if code, body := f.mbox("1", false, true); code != http.StatusConflict || !strings.Contains(body, "v1 is missing 2/2") {
		t.Errorf("a version not all come: %d %q", code, body)
	}
	f.deliver(f.mail(bob, "[PATCH 2/2] two", "Message-ID: <s2@example.org>\nIn-Reply-To: <s0@example.org>\n", "Second.\nFrom the start.\n---\n a.txt | 2 +-\n\n"+strings.NewReplacer("-one", "-two", "+two", "+three").Replace(diff)), "proj@forge.example")
	f.deliver(f.mail("Ann <ann@example.org>", "Re: [PATCH 0/2] Two things", "Message-ID: <r1@example.org>\nIn-Reply-To: <s0@example.org>\n", "Looks good.\n"), "proj@forge.example")
	f.deliver(f.mail("Dan <dan@example.org>", "An issue", "Message-ID: <i1@example.org>\n", "Broken.\n"), "proj@forge.example")

	code, all := f.mbox("1", false, false)
	if code != http.StatusOK || strings.Count(all, fromLine) != 4 {
		t.Fatalf("the thread: %d\n%s", code, all)
	}
	for _, want := range []string{"Subject: [PATCH 0/2] Two things\n", "Message-ID: <s0@example.org>\n", "From: Bob <bob@example.org>\n", "\n>From the start.\n", "Looks good."} {
		if !strings.Contains(all, want) {
			t.Errorf("the thread has no %q:\n%s", want, all)
		}
	}
	for _, gone := range []string{"\r", "Received:", "Authentication-Results:", "DKIM-Signature:", "\nCc:", "\nTo:"} {
		if strings.Contains(all, gone) {
			t.Errorf("the thread has %q:\n%s", gone, all)
		}
	}

	code, patches := f.mbox("1", false, true)
	if code != http.StatusOK || strings.Count(patches, fromLine) != 2 || strings.Contains(patches, "A cover.") || strings.Contains(patches, "Looks good.") ||
		!strings.Contains(patches, "\nFrom the start.\n") {
		t.Fatalf("the patches: %d\n%s", code, patches)
	}
	if code, body := f.mbox("2", false, true); code != http.StatusUnprocessableEntity || !strings.Contains(body, "an issue, not a patch") {
		t.Errorf("an issue's patches: %d %q", code, body)
	}
	if code, _ := f.mbox("3", false, false); code != http.StatusNotFound {
		t.Errorf("no thread 3: %d", code)
	}

	// A patch hidden is missing, to anyone but the admin.
	th, _ := f.thread(true)
	f.call(http.MethodPost, api.PathHide, api.HideRequest{Repo: "id-proj", Num: 1, Message: th.Messages[2].ID, Hidden: api.Unwanted}, nil)
	if code, body := f.mbox("1", false, true); code != http.StatusConflict || !strings.Contains(body, "v1 is missing 2/2") {
		t.Errorf("a patch hidden: %d %q", code, body)
	}
	if code, _ := f.mbox("1", true, true); code != http.StatusOK {
		t.Errorf("a patch hidden, to the admin: %d", code)
	}

	gitAm(t, patches, []string{"one\n\nFirst.", "two\n\nSecond.\nFrom the start."})
}

// gitAm applies mbox with git am, to a repository with a.txt "one", and
// checks the commits it makes have the messages want.
func gitAm(t *testing.T, mbox string, want []string) {
	t.Helper()
	if _, err := exec.LookPath("git"); err != nil {
		if os.Getenv("SSHTASH_REQUIRE_GIT") != "" {
			t.Fatal("git is required")
		}
		t.Skip("no git")
	}
	dir := t.TempDir()
	run := func(stdin string, args ...string) string {
		t.Helper()
		cmd := exec.Command("git", args...)
		cmd.Dir, cmd.Stdin = dir, strings.NewReader(stdin)
		cmd.Env = append(os.Environ(), "GIT_CONFIG_GLOBAL=/dev/null", "GIT_CONFIG_NOSYSTEM=1",
			"GIT_AUTHOR_NAME=t", "GIT_AUTHOR_EMAIL=t@example.org", "GIT_COMMITTER_NAME=t", "GIT_COMMITTER_EMAIL=t@example.org")
		out, err := cmd.CombinedOutput()
		if err != nil {
			t.Fatalf("git %s: %v\n%s", strings.Join(args, " "), err, out)
		}
		return string(out)
	}
	run("", "init", "-q")
	if err := os.WriteFile(filepath.Join(dir, "a.txt"), []byte("one\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	run("", "add", "a.txt")
	run("", "commit", "-qm", "base")
	run(mbox, "am", "-q")
	for i, msg := range want {
		if got := strings.TrimSpace(run("", "log", "-1", "--format=%B", "HEAD~"+string(rune('0'+len(want)-1-i)))); got != msg {
			t.Errorf("commit %d: %q, want %q", i+1, got, msg)
		}
	}
}
