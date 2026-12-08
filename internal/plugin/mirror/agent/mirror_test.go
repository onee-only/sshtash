// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6"
	gossh "golang.org/x/crypto/ssh"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/kv"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/units"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
	"github.com/onee-only/sshtash/tests/utils/gitserver"
	plugin_util "github.com/onee-only/sshtash/tests/utils/plugin"
	"github.com/onee-only/sshtash/tests/utils/require"
)

// served is a repository served over https, at URL, asking for u and p
// if user is set.
type served struct {
	*gitserver.Server
	URL  string
	CA   string   // a file of the certificate that trusts it
	auth git.Auth // nil for none
}

func serve(t *testing.T, fixture func(billy.Filesystem, string) *git_util.Builder, user, password string) *served {
	t.Helper()
	r := &served{Server: gitserver.New(t, fixture)}
	if user != "" {
		r.auth = git.HTTPBasic(user, password)
	}
	var ca []byte
	r.URL, ca = r.HTTPS(t, user, password)
	r.CA = filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(r.CA, ca, 0o600); err != nil {
		t.Fatal(err)
	}
	return r
}

// refs is the branches and tags at the remote, as git.LsRemote lists them.
func (r *served) refs(t *testing.T) map[string]string {
	t.Helper()
	listed, err := git.LsRemote(t.Context(), git.Remote{URL: r.URL, CABundle: require.Must(os.ReadFile(r.CA))(t), Auth: r.auth})
	if err != nil {
		t.Fatal(err)
	}
	out := map[string]string{}
	for _, ref := range listed {
		if isBranchOrTag(ref.Name) && ref.Hash != "" {
			out[ref.Name] = ref.Hash
		}
	}
	return out
}

func isBranchOrTag(name string) bool {
	return strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/tags/")
}

// local is the branches and tags of the repository id.
func local(t *testing.T, host plugin.Host, id metadata.RepoID) map[string]string {
	t.Helper()
	r, err := host.Pool.Open(id)
	if err != nil {
		t.Fatal(err)
	}
	refs, err := r.Refs(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	for name := range refs {
		if !isBranchOrTag(name) {
			delete(refs, name)
		}
	}
	return refs
}

// adminSection is the Mirror section of the repository name's Manage
// tab, selected.
func adminSection(t *testing.T, h *plugin_util.Harness, name string) ext.Section {
	t.Helper()
	sections := h.Sections(name)
	if len(sections) != 1 || sections[0].Title() != "Mirror" {
		t.Fatalf("sections of %s: %v", name, sections)
	}
	s, _ := sections[0].Update(ext.SelectMsg{Selected: true})
	return s
}

func same(a, b map[string]string) bool {
	if len(a) != len(b) {
		return false
	}
	for k, v := range a {
		if b[k] != v {
			return false
		}
	}
	return true
}

// started runs the plugin over h, with table, and returns it and its Host.
func started(t *testing.T, h *plugin_util.Harness, table map[string]any) (*Mirror, plugin.Host) {
	t.Helper()
	m := New().(*Mirror)
	m.tick = time.Hour // due is called by the tests
	host := h.Start(plugin.Manifest{Name: Name, New: func() plugin.Agent { return m }}, table)
	return m, host
}

// settle waits for the plugin to be told of every change, and to sync
// what that queued.
func settle(t *testing.T, h *plugin_util.Harness, m *Mirror) {
	t.Helper()
	deadline := time.Now().Add(10 * time.Second)
	for {
		h.Settle()
		if m.queue.idle() {
			h.Settle()
			if m.queue.idle() {
				return
			}
		}
		if time.Now().After(deadline) {
			t.Fatal("the mirrors did not settle")
		}
		time.Sleep(5 * time.Millisecond)
	}
}

// TestFetchFailed checks a fetch that fails, changing nothing, leaves the
// repository's LastUpdate.
func TestFetchFailed(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("mirror", nil)
	m, host := started(t, h, nil)
	if _, err := m.fetch(t.Context(), repo.Path, git.Remote{URL: "https://127.0.0.1:1/x.git"}, git.SyncOptions{}); err == nil {
		t.Fatal("fetched from nowhere")
	}
	if now, err := host.Repos.GetByPath(t.Context(), repo.Path); err != nil || !now.LastUpdate.Equal(repo.LastUpdate) {
		t.Errorf("LastUpdate %v, %v; was %v", now.LastUpdate, err, repo.LastUpdate)
	}
}

// TestPull checks a pull mirror is fetched as it is set, made the
// remote's, refuses pushes, and is fetched again once its interval is
// over.
func TestPull(t *testing.T) {
	up := serve(t, git_util.Branched, "", "")
	h := plugin_util.New(t)
	repo := h.AddRepo("mirror", nil)
	m, host := started(t, h, map[string]any{"ca_files": []any{up.CA}})

	if err := m.store.setPull(repo.Path, Pull{URL: up.URL}); err != nil {
		t.Fatal(err)
	}
	m.syncNow(job{id: repo.Path})
	settle(t, h, m)
	if got, want := local(t, host, repo.Path), up.refs(t); len(want) == 0 || !same(got, want) {
		t.Errorf("fetched %v, want %v", got, want)
	}
	if head, err := require.Must(host.Pool.Open(repo.Path))(t).HeadRef(t.Context()); err != nil || head.Name != "feature/widget" {
		t.Errorf("HEAD %+v, %v: not the remote's", head, err)
	}
	st := require.Must(m.store.state(job{id: repo.Path}))(t)
	if st.failing() || st.LastOK.IsZero() || st.NextTry.Before(st.LastOK.Add(59*time.Minute)) {
		t.Errorf("state %+v", st)
	}
	if err := h.PreReceive("mirror", git.RefUpdate{Name: "refs/heads/x"}); err == nil || !strings.Contains(err.Error(), "is a mirror of "+up.URL) {
		t.Errorf("a push to the mirror: %v", err)
	}

	// The remote moves on: not fetched before the interval is over.
	up.Builder.Write("new.txt", "new\n").Commit("new")
	m.due()
	settle(t, h, m)
	if same(local(t, host, repo.Path), up.refs(t)) {
		t.Fatal("fetched before its time")
	}
	m.now = func() time.Time { return time.Now().Add(2 * time.Hour) }
	m.due()
	settle(t, h, m)
	if got, want := local(t, host, repo.Path), up.refs(t); !same(got, want) {
		t.Errorf("fetched %v, want %v", got, want)
	}
}

// TestPullInterval checks a pull mirror with its own interval is tried
// again at that interval, not the plugin's.
func TestPullInterval(t *testing.T) {
	up := serve(t, git_util.Branched, "", "")
	h := plugin_util.New(t)
	repo := h.AddRepo("mirror", nil)
	m, _ := started(t, h, map[string]any{"ca_files": []any{up.CA}})

	// The plugin's interval is an hour; this mirror's is a day.
	day := units.Duration(24 * time.Hour)
	if err := m.store.setPull(repo.Path, Pull{URL: up.URL, Interval: day}); err != nil {
		t.Fatal(err)
	}
	m.syncNow(job{id: repo.Path})
	settle(t, h, m)
	st := require.Must(m.store.state(job{id: repo.Path}))(t)
	if st.failing() || st.NextTry.Before(st.LastOK.Add(23*time.Hour)) {
		t.Errorf("state %+v: next try is not a day off", st)
	}
}

// pushTable is a configuration with the credential tok for the remote.
func pushTable(t *testing.T, up *served) map[string]any {
	t.Helper()
	pw := filepath.Join(t.TempDir(), "token")
	if err := os.WriteFile(pw, []byte("p\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	return map[string]any{
		"ca_files": []any{up.CA},
		"credentials": map[string]any{
			"tok": map[string]any{"hosts": []any{"127.0.0.1"}, "username": "u", "password_file": pw},
		},
	}
}

// TestPush checks a push mirror is pushed to as the repository changes,
// and not when it has not, with the credential it is given; and that one
// with a credential not offered to its host is not.
func TestPush(t *testing.T) {
	up := serve(t, nil, "u", "p")
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, host := started(t, h, pushTable(t, up))
	settle(t, h, m)

	p, err := m.store.addPush(repo.Path, Push{URL: up.URL, Credential: "tok"}, time.Now())
	if err != nil {
		t.Fatal(err)
	}
	h.Changed("proj")
	settle(t, h, m)
	if got, want := up.refs(t), local(t, host, repo.Path); !same(got, want) {
		t.Errorf("remote %v, want %v", got, want)
	}
	st := require.Must(m.store.state(job{id: repo.Path, push: p.ID}))(t)
	if st.failing() || st.Pushed == "" {
		t.Errorf("state %+v", st)
	}
	pushes := up.Pushes()
	h.Changed("proj") // nothing changed
	settle(t, h, m)
	if up.Pushes() != pushes {
		t.Error("pushed again what was pushed")
	}

	bad := require.Must(m.store.addPush(repo.Path, Push{URL: strings.Replace(up.URL, "127.0.0.1", "localhost", 1), Credential: "tok"}, time.Now()))(t)
	h.Changed("proj")
	settle(t, h, m)
	if st := require.Must(m.store.state(job{id: repo.Path, push: bad.ID}))(t); !strings.Contains(st.Err, "not offered to localhost") || st.NextTry.IsZero() {
		t.Errorf("a credential not offered: %+v", st)
	}

	h.RemoveRepo("proj")
	settle(t, h, m)
	if ms := require.Must(m.store.mirrors(repo.Path))(t); len(ms.Pushes) != 0 || len(ms.States) != 0 {
		t.Errorf("a deleted repository's mirrors are kept: %+v", ms)
	}
}

// TestTrust checks a host met is trusted, its line added to known_hosts;
// but not if it offers another key than the one shown, met again since.
func TestTrust(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, nil)
	p := require.Must(m.store.addPush(repo.Path, Push{URL: "ssh://git@host.example/x.git"}, time.Now()))(t)
	j := job{id: repo.Path, push: p.ID}
	if err := m.store.setState(j, State{Err: "unknown", Unknown: "host.example"}); err != nil {
		t.Fatal(err)
	}
	if err := m.store.setPending(Pending{Host: "host.example", Fingerprint: "SHA256:x", Line: "host.example ssh-ed25519 AAAA"}); err != nil {
		t.Fatal(err)
	}
	// Shown SHA256:x, the admin trusts it; met again first, it offered
	// another key.
	if err := m.store.setPending(Pending{Host: "host.example", Fingerprint: "SHA256:y", Line: "host.example ssh-ed25519 BBBB"}); err != nil {
		t.Fatal(err)
	}
	for _, fp := range []string{"SHA256:x", ""} {
		if err := m.trust(repo.Path, "host.example", fp); err == nil {
			t.Errorf("trusted the key %q, the host offering another", fp)
		}
	}
	if raw, _ := os.ReadFile(m.conf.KnownHosts); len(raw) != 0 {
		t.Errorf("known_hosts %q, trusting none", raw)
	}
	if err := m.store.setPending(Pending{Host: "host.example", Fingerprint: "SHA256:x", Line: "host.example ssh-ed25519 AAAA"}); err != nil {
		t.Fatal(err)
	}
	if err := m.trust(repo.Path, "host.example", "SHA256:x"); err != nil {
		t.Fatal(err)
	}
	if raw, err := os.ReadFile(m.conf.KnownHosts); err != nil || string(raw) != "host.example ssh-ed25519 AAAA\n" {
		t.Errorf("known_hosts %q, %v", raw, err)
	}
	if pending := require.Must(m.store.pending())(t); len(pending) != 0 {
		t.Errorf("still pending: %v", pending)
	}
	if err := m.trust(repo.Path, "host.example", "SHA256:x"); err == nil {
		t.Error("trusted what is not pending")
	}
}

// TestConfig checks what the configuration refuses.
func TestConfig(t *testing.T) {
	pw := filepath.Join(t.TempDir(), "pw")
	if err := os.WriteFile(pw, []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	open := filepath.Join(t.TempDir(), "open")
	if err := os.WriteFile(open, []byte("x"), 0o644); err != nil {
		t.Fatal(err)
	}
	for says, c := range map[string]Credential{
		"hosts is empty":       {Username: "u", PasswordFile: pw},
		"either password_file": {Hosts: []string{"h"}},
		"username is for":      {Hosts: []string{"h"}, Username: "u", SSHKey: "k"},
		"needs a username":     {Hosts: []string{"h"}, PasswordFile: pw},
		"not a host name":      {Hosts: []string{"h/x"}, SSHKey: "k"},
		"read by others":       {Hosts: []string{"h"}, Username: "u", PasswordFile: open},
	} {
		conf := defaults()
		conf.Credentials = map[string]Credential{"c": c}
		if err := conf.Validate(); err == nil || !strings.Contains(err.Error(), says) {
			t.Errorf("%s: %v", says, err)
		}
	}
	conf := defaults()
	conf.Interval = units.Duration(time.Minute)
	if err := conf.Validate(); err == nil {
		t.Error("an interval of a minute")
	}
	if conf := defaults(); conf.Validate() != nil {
		t.Error("the defaults are refused")
	}
}

// TestSectionAddPush checks the admin adds a push mirror in its section: the
// remote checked, then saved.
func TestSectionAddPush(t *testing.T) {
	up := serve(t, git_util.Tagged, "u", "p")
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, pushTable(t, up))

	tab := drive.Press(adminSection(t, h, "proj").SetSize(100, 30), "a")
	if !tab.Typing() {
		t.Fatal("the form does not take the keys")
	}
	tab = drive.Send(tab, tea.PasteMsg{Content: up.URL})
	if !strings.Contains(tab.View(), "‹ tok ›") {
		t.Errorf("the one credential offered is not chosen:\n%s", tab.View())
	}
	tab = drive.Press(tab, "enter")
	if !strings.Contains(tab.View(), "deleted, the rest forced") {
		t.Errorf("no warning of a remote with refs:\n%s", tab.View())
	}
	tab = drive.Press(tab, "enter")
	if tab.Typing() {
		t.Fatalf("not saved:\n%s", tab.View())
	}
	ms := require.Must(m.store.mirrors(repo.Path))(t)
	if len(ms.Pushes) != 1 || ms.Pushes[0].URL != up.URL || ms.Pushes[0].Credential != "tok" || ms.Pushes[0].Keep {
		t.Errorf("saved %+v", ms.Pushes)
	}
	if !strings.Contains(tab.View(), up.URL) {
		t.Errorf("the mirror is not listed:\n%s", tab.View())
	}

	// Removed, once confirmed.
	tab = drive.Press(tab, "down", "x", "n")
	if len(require.Must(m.store.mirrors(repo.Path))(t).Pushes) != 1 {
		t.Error("removed without y")
	}
	drive.Press(tab, "x", "y")
	if len(require.Must(m.store.mirrors(repo.Path))(t).Pushes) != 0 {
		t.Error("not removed")
	}
}

// TestSectionPullConfirm checks making a repository with branches a mirror
// needs its name typed, and that anyone else sees what a public one is a
// mirror of, when it needs no credentials.
func TestSectionPullConfirm(t *testing.T) {
	up := serve(t, git_util.Branched, "", "")
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, map[string]any{"ca_files": []any{up.CA}})

	tab := drive.Press(adminSection(t, h, "proj").SetSize(100, 30), "m")
	tab = drive.Send(tab, tea.PasteMsg{Content: up.URL})
	tab = drive.Press(tab, "enter")
	if !strings.Contains(tab.View(), "Type its name, proj, to confirm") {
		t.Fatalf("no confirmation asked:\n%s", tab.View())
	}
	tab = drive.Press(tab, "enter", "x", "enter")
	if require.Must(m.store.mirrors(repo.Path))(t).Pull != nil {
		t.Fatal("saved without the name")
	}
	if labels := h.Labels("proj", access.Viewer{}); len(labels) != 0 {
		t.Errorf("labels of no mirror: %v", labels)
	}
	tab = drive.Press(tab, "backspace")
	tab = drive.Send(tab, tea.PasteMsg{Content: "proj"})
	if !h.Relabeled(func() { tab, _ = tab.Update(drive.Key("enter")) }) {
		t.Error("the screens are not told to relabel")
	}
	if ms := require.Must(m.store.mirrors(repo.Path))(t); ms.Pull == nil || ms.Pull.URL != up.URL || tab.Typing() {
		t.Fatalf("not saved: %+v\n%s", ms.Pull, tab.View())
	}
	want := ext.Label{Tag: "mirror", Note: "Mirror of " + up.URL}
	if labels := h.Labels("proj", access.Viewer{}); len(labels) != 1 || labels[0] != want {
		t.Errorf("labels %v, want %v", labels, want)
	}
}

// TestLabelsHideCredentialed checks what a repository is a mirror of is not
// said to anyone but the admin when it is reached with credentials.
func TestLabelsHideCredentialed(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", nil)
	m, _ := started(t, h, nil)
	if err := m.store.setPull(repo.Path, Pull{URL: "https://example.com/private.git", Credential: "tok"}); err != nil {
		t.Fatal(err)
	}
	if l := h.Labels("proj", access.Viewer{}); len(l) != 1 || l[0] != (ext.Label{Tag: "mirror", Note: "Mirror"}) {
		t.Errorf("anyone's: %v", l)
	}
	if l := h.Labels("proj", access.Viewer{Admin: true}); len(l) != 1 || l[0].Note != "Mirror of https://example.com/private.git" {
		t.Errorf("the admin's: %v", l)
	}
}

// TestSectionScrolls checks a section too short for its mirrors shows the one
// selected, saying what is above and below; and, left, none selected.
func TestSectionScrolls(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", nil)
	m, _ := started(t, h, nil)
	for i := range 10 {
		if _, err := m.store.addPush(repo.Path, Push{URL: fmt.Sprintf("https://example.com/%d.git", i)}, time.Now().Add(time.Duration(i))); err != nil {
			t.Fatal(err)
		}
	}
	tab := adminSection(t, h, "proj").SetSize(80, 8)
	view := func() string { return ansi.Strip(tab.View()) }
	if v := view(); strings.Count(v, "\n") >= 8 || !strings.Contains(v, "Mirror of") || !strings.Contains(v, "more") {
		t.Errorf("the top:\n%s", v)
	}
	tab = drive.Press(tab, "j", "j", "j", "j", "j", "j", "j", "j", "j", "j")
	v := view()
	if strings.Count(v, "\n") >= 8 || !strings.Contains(v, "> https://example.com/9.git") || !strings.Contains(v, "↑") {
		t.Errorf("the last, selected:\n%s", v)
	}
	// Left, it shows no row selected.
	if tab, _ = tab.Update(ext.SelectMsg{}); strings.Contains(view(), ">") {
		t.Errorf("left:\n%s", view())
	}
}

// TestSSH checks a push mirror over ssh: with the key the plugin makes,
// refused by a host it does not know, which is waiting to be trusted, then
// pushed to once it is.
func TestSSH(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	key := filepath.Join(t.TempDir(), "keys", "mirror")
	m, host := started(t, h, map[string]any{"credentials": map[string]any{
		"deploy": map[string]any{"hosts": []any{"127.0.0.1"}, "ssh_key": key},
	}})
	settle(t, h, m)
	line, err := m.publicKey("deploy")
	if err != nil {
		t.Fatalf("the key was not made: %v", err)
	}
	pub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	up := gitserver.New(t, nil)
	addr := up.SSH(t, pub)

	p := require.Must(m.store.addPush(repo.Path, Push{URL: "ssh://git@" + addr + gitserver.Path, Credential: "deploy"}, time.Now()))(t)
	j := job{id: repo.Path, push: p.ID}
	m.syncNow(j)
	settle(t, h, m)
	st := require.Must(m.store.state(j))(t)
	if st.Unknown == "" || !strings.Contains(st.Err, "unknown host") {
		t.Fatalf("an unknown host: %+v", st)
	}
	pending := require.Must(m.store.pending())(t)
	if len(pending) != 1 || pending[0].Host != st.Unknown || !strings.HasPrefix(pending[0].Fingerprint, "SHA256:") {
		t.Fatalf("pending %+v", pending)
	}

	if err := m.trust(repo.Path, st.Unknown, pending[0].Fingerprint); err != nil {
		t.Fatal(err)
	}
	settle(t, h, m)
	if st := require.Must(m.store.state(j))(t); st.failing() {
		t.Fatalf("trusted, still: %+v", st)
	}
	rem := git.Remote{URL: "ssh://git@" + addr + gitserver.Path}
	raw := require.Must(os.ReadFile(key))(t)
	rem.Auth = require.Must(git.SSHKey(raw, m.conf.KnownHosts))(t)
	listed, err := git.LsRemote(t.Context(), rem)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, r := range listed {
		if isBranchOrTag(r.Name) {
			got[r.Name] = r.Hash
		}
	}
	if want := local(t, host, repo.Path); !same(got, want) {
		t.Errorf("remote %v, want %v", got, want)
	}
}

// TestSectionRefusesUnanswered checks no mirror, pull or push, is saved of a
// remote that does not answer, however often enter is pressed: here one
// whose certificate is not trusted.
func TestSectionRefusesUnanswered(t *testing.T) {
	for _, key := range []string{"m", "a"} {
		up := serve(t, git_util.Branched, "", "")
		h := plugin_util.New(t)
		repo := h.AddRepo("proj", nil)
		m, _ := started(t, h, nil) // no ca_files: the remote is not trusted
		tab := drive.Press(adminSection(t, h, "proj").SetSize(100, 30), key)
		tab = drive.Send(tab, tea.PasteMsg{Content: up.URL})
		tab = drive.Press(tab, "enter", "enter", "enter")
		if ms := require.Must(m.store.mirrors(repo.Path))(t); ms.Pull != nil || len(ms.Pushes) != 0 {
			t.Fatalf("%s: saved a mirror of a remote that did not answer: %+v", key, ms)
		}
		if v := ansi.Strip(tab.View()); !strings.Contains(v, "did not answer") || !strings.Contains(v, "is not saved") {
			t.Errorf("%s: not said:\n%s", key, v)
		}
		if !slices.ContainsFunc(tab.Hints(), func(h keyhint.Binding) bool { return h.Desc == "check again" }) {
			t.Errorf("%s: hints %v", key, tab.Hints())
		}
	}
}

// TestSectionPullTrustsHost checks a pull mirror over ssh, of a host not known,
// is made once the host is trusted from the form.
func TestSectionPullTrustsHost(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", nil)
	key := filepath.Join(t.TempDir(), "mirror")
	m, _ := started(t, h, map[string]any{"credentials": map[string]any{
		"deploy": map[string]any{"hosts": []any{"127.0.0.1"}, "ssh_key": key},
	}})
	line, err := m.publicKey("deploy")
	if err != nil {
		t.Fatal(err)
	}
	pub, _, _, _, err := gossh.ParseAuthorizedKey([]byte(line))
	if err != nil {
		t.Fatal(err)
	}
	addr := gitserver.New(t, git_util.Branched).SSH(t, pub)

	tab := drive.Press(adminSection(t, h, "proj").SetSize(100, 30), "m")
	tab = drive.Send(tab, tea.PasteMsg{Content: "ssh://git@" + addr + gitserver.Path})
	tab = drive.Press(tab, "enter", "enter")
	if require.Must(m.store.mirrors(repo.Path))(t).Pull != nil {
		t.Fatal("made a mirror of a host not known")
	}
	if v := ansi.Strip(tab.View()); !strings.Contains(v, "unknown host") || !strings.Contains(v, "ctrl+t") {
		t.Fatalf("not said:\n%s", v)
	}
	tab = drive.Press(tab, "ctrl+t")
	if v := ansi.Strip(tab.View()); !strings.Contains(v, "The remote has") {
		t.Fatalf("not checked again once trusted:\n%s", v)
	}
	tab = drive.Press(tab, "enter")
	if p := require.Must(m.store.mirrors(repo.Path))(t).Pull; p == nil || p.Credential != "deploy" {
		t.Fatalf("not saved: %+v\n%s", p, tab.View())
	}
}

// TestSectionPullInterval checks the admin sets a pull mirror's own interval on
// its section, as a number and a unit.
func TestSectionPullInterval(t *testing.T) {
	up := serve(t, git_util.Branched, "", "")
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", nil) // no refs: no name to confirm
	m, _ := started(t, h, map[string]any{"ca_files": []any{up.CA}})

	tab := drive.Press(adminSection(t, h, "proj").SetSize(100, 30), "m")
	tab = drive.Send(tab, tea.PasteMsg{Content: up.URL})
	// To the interval: field 2 the number, field 3 the unit. Hours is the
	// default, so one right makes it days.
	tab = drive.Press(tab, "tab", "tab", "3", "tab", "right")
	if v := ansi.Strip(tab.View()); !strings.Contains(v, "3") || !strings.Contains(v, "‹ days ›") {
		t.Fatalf("the interval is not shown as 3 days:\n%s", v)
	}
	tab = drive.Press(tab, "enter", "enter")
	if p := require.Must(m.store.mirrors(repo.Path))(t).Pull; p == nil || time.Duration(p.Interval) != 72*time.Hour {
		t.Fatalf("saved interval %+v, want 3 days:\n%s", p, ansi.Strip(tab.View()))
	}

	// An interval under the minimum is refused. Minutes is first, one left
	// from hours.
	h.AddRepo("proj2", nil)
	tab = drive.Press(adminSection(t, h, "proj2").SetSize(100, 30), "m")
	tab = drive.Send(tab, tea.PasteMsg{Content: up.URL})
	tab = drive.Press(tab, "tab", "tab", "1", "tab", "left") // one minute, under the five
	if v := ansi.Strip(tab.View()); !strings.Contains(v, "The interval is under") {
		t.Errorf("an interval of a minute is not refused:\n%s", v)
	}
}

// TestSectionWakes checks the section waits for the mirrors to change, and reads
// them again once they have: no reading every while.
func TestSectionWakes(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, map[string]any{})
	tab := adminSection(t, h, "proj").SetSize(100, 30)
	tab, wait := tab.Update(tab.Init()())
	woke := make(chan tea.Msg, 1)
	go func() { woke <- wait() }()
	select {
	case msg := <-woke:
		t.Fatalf("woken before a change: %#v", msg)
	default:
	}
	if err := m.store.setPull(repo.Path, Pull{URL: "https://example.org/x.git"}); err != nil {
		t.Fatal(err)
	}
	select {
	case msg := <-woke:
		tab, _ = tab.Update(msg)
	case <-time.After(10 * time.Second):
		t.Fatal("not woken by the change")
	}
	if !strings.Contains(ansi.Strip(tab.View()), "https://example.org/x.git") {
		t.Errorf("after:\n%s", ansi.Strip(tab.View()))
	}
}

// TestRemovePull checks removePull deletes a repository's pull mirror and
// the state of how it last synced, both.
func TestRemovePull(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, map[string]any{})

	j := job{id: repo.Path}
	if err := m.store.setPull(repo.Path, Pull{URL: "https://example.org/x.git"}); err != nil {
		t.Fatal(err)
	}
	if err := m.store.setState(j, State{Err: "boom", Failures: 1}); err != nil {
		t.Fatal(err)
	}
	// Both are there before the removal.
	if ms := require.Must(m.store.mirrors(repo.Path))(t); ms.Pull == nil {
		t.Fatal("the pull is not set")
	}
	if st := require.Must(m.store.state(j))(t); st.Err != "boom" {
		t.Fatalf("the state is not set: %+v", st)
	}

	if err := m.store.removePull(repo.Path); err != nil {
		t.Fatal(err)
	}
	var pull, state bool
	if err := m.store.kv.View(func(b kv.Bucket) error {
		pull = b.Get(key("pull", repo.Path)) != nil
		state = b.Get(j.stateKey()) != nil
		return nil
	}); err != nil {
		t.Fatal(err)
	}
	if pull {
		t.Error("the pull config is kept")
	}
	if state {
		t.Error("the sync state is kept")
	}
}

// TestSectionOnScreen checks the Mirror section's form works on the
// Manage tab of the screen a session opens: while it is typing, it takes
// the keys the tab and the screen would otherwise, q among them, and a
// paste; and the mirror it saves is listed there.
func TestSectionOnScreen(t *testing.T) {
	up := serve(t, git_util.Tagged, "u", "p")
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	m, _ := started(t, h, pushTable(t, up))

	l := h.Screen("proj", access.Viewer{Admin: true}, 100, 30)
	plain := l.View
	until := func(what string, ok func() bool) {
		t.Helper()
		if !l.Until(func(string) bool { return ok() }, 10*time.Second) {
			t.Fatalf("waited in vain until %s:\n%s", what, plain())
		}
	}
	until("the screen has loaded", func() bool {
		return strings.Contains(plain(), "README    Code    History    Manage") && strings.Contains(plain(), "now with docs")
	})
	l.Press("shift+tab", "s")
	until("Mirror is selected, on Manage", func() bool { return strings.Contains(plain(), "a add push mirror") })
	l.Press("a")
	until("the form is shown", func() bool { return strings.Contains(plain(), "Add a push mirror") })
	l.Press("q", "backspace")
	l.Send(tea.PasteMsg{Content: up.URL})
	until("the form takes the paste", func() bool {
		return strings.Contains(plain(), up.URL) && strings.Contains(plain(), "‹ tok ›")
	})
	if l.Left() {
		t.Fatal("q in the form left the screen")
	}
	l.Press("enter")
	until("the remote is checked", func() bool { return strings.Contains(plain(), "enter saves.") })
	l.Press("enter")
	until("the mirror is saved, and listed", func() bool {
		ms, err := m.store.mirrors(repo.Path)
		return err == nil && len(ms.Pushes) == 1 && strings.Contains(plain(), up.URL) && !strings.Contains(plain(), "‹ tok ›")
	})
	if ms := require.Must(m.store.mirrors(repo.Path))(t); ms.Pushes[0].URL != up.URL {
		t.Errorf("saved %+v", ms.Pushes)
	}
}
