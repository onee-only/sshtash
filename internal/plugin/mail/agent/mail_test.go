// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent_test

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"net"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/emersion/go-smtp"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/mail/agent"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/daemon"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/drive"
	plugin_util "github.com/onee-only/sshtash/tests/utils/plugin"
)

// served is a daemon of the test's, and the plugin run over it.
type served struct {
	h    *plugin_util.Harness
	lmtp string // the daemon's LMTP socket
}

func serve(t *testing.T) *served {
	t.Helper()
	// A socket's path is short: not under t.TempDir.
	dir, err := os.MkdirTemp("", "mail")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(dir) })
	conf := filepath.Join(dir, "mail.toml")
	body := `socket = "unix://` + filepath.Join(dir, "d.sock") + `"
data = "` + filepath.Join(dir, "data") + `"
domain = "forge.example"
admins = ["admin@example.org"]
[smtp]
lmtp = "unix://` + filepath.Join(dir, "lmtp.sock") + `"
`
	if err := os.WriteFile(conf, []byte(body), 0o600); err != nil {
		t.Fatal(err)
	}
	c, err := daemon.Load(conf)
	if err != nil {
		t.Fatal(err)
	}
	d, err := daemon.New(c, slog.New(slog.NewTextHandler(io.Discard, nil)))
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- d.Run(ctx) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Error(err)
		}
		_ = d.Close()
	})

	// The plugin is started once the daemon listens, or it would be told
	// the daemon is down, waiting a while to ask again.
	for _, sock := range []string{"d.sock", "lmtp.sock"} {
		listening(t, filepath.Join(dir, sock))
	}

	h := plugin_util.New(t)
	h.AddRepo("proj", plugin_util.Linear)
	h.Start(plugin.Manifest{Name: agent.Name, New: agent.New}, map[string]any{"endpoint": "unix://" + filepath.Join(dir, "d.sock")})
	s := &served{h: h, lmtp: filepath.Join(dir, "lmtp.sock")}
	// proj takes nothing new, until the admin says it takes all.
	s.wait(t, func() bool {
		return strings.HasPrefix(view(mailSection(t, h)), "Closed\n")
	}, "the plugin told the daemon of proj")
	setAccepts(t, h, "Issues and patches")
	s.wait(t, func() bool { return len(h.Labels("proj", access.Viewer{})) > 0 }, "proj was labelled")
	return s
}

// listening waits until a unix socket at path takes connections.
func listening(t *testing.T, path string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); ; time.Sleep(10 * time.Millisecond) {
		conn, err := net.Dial("unix", path)
		if err == nil {
			_ = conn.Close()
			return
		}
		if time.Now().After(deadline) {
			t.Fatalf("%s does not listen: %v", path, err)
		}
	}
}

func (s *served) wait(t *testing.T, ok func() bool, what string) {
	t.Helper()
	for deadline := time.Now().Add(10 * time.Second); !ok(); {
		if time.Now().After(deadline) {
			t.Fatal("waited in vain until " + what)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

// mail sends raw to proj@forge.example, over LMTP.
func (s *served) mail(t *testing.T, raw string) {
	t.Helper()
	conn, err := net.Dial("unix", s.lmtp)
	if err != nil {
		t.Fatal(err)
	}
	c := smtp.NewClientLMTP(conn)
	defer func() { _ = c.Close() }()
	if err := c.Hello("mx.test"); err != nil {
		t.Fatal(err)
	}
	if err := c.SendMail("sender@elsewhere.example", []string{"proj@forge.example"}, strings.NewReader(strings.ReplaceAll(raw, "\n", "\r\n"))); err != nil {
		t.Fatal(err)
	}
}

func view(v interface{ View() string }) string { return ansi.Strip(v.View()) }

// mailSection is proj's Mail section, read.
func mailSection(t *testing.T, h *plugin_util.Harness) ext.Section {
	t.Helper()
	sections := h.Sections("proj")
	if len(sections) != 1 || sections[0].Title() != "Mail" {
		t.Fatalf("sections %v", sections)
	}
	s := sections[0].SetSize(120, 40)
	return drive.Run(s, s.Init())
}

// setAccepts has proj take what the choice named name says, as the admin
// does in its Mail section: selecting it, switching to the choice, and
// saving it.
func setAccepts(t *testing.T, h *plugin_util.Harness, name string) {
	t.Helper()
	s := drive.Send(mailSection(t, h), tea.Msg(ext.SelectMsg{Selected: true}))
	for range choicesLen {
		if strings.HasPrefix(view(s), "‹ "+name+" ›") {
			break
		}
		s = drive.Press(s, "right")
	}
	if s = drive.Press(s, "enter"); s.Typing() || !strings.HasPrefix(view(s), "‹ "+name+" ›\n") {
		t.Fatalf("set to %s: typing %v:\n%s", name, s.Typing(), view(s))
	}
}

// choicesLen is how many choices the Mail section switches between.
const choicesLen = 3

// hidden reports whether proj's tab named title is hidden from v.
func hidden(t *testing.T, h *plugin_util.Harness, title string, v access.Viewer) bool {
	t.Helper()
	return tabNamed(t, h, title, v).(ext.Hider).Hidden()
}

func tabNamed(t *testing.T, h *plugin_util.Harness, title string, v access.Viewer) ext.Tab {
	t.Helper()
	for _, tab := range h.Tabs("proj", v) {
		if tab.Title() == title {
			return tab.SetSize(120, 40)
		}
	}
	t.Fatalf("no %s tab", title)
	return nil
}

// TestIssues checks an issue mailed is labelled, listed, opened, and
// closed by the admin.
func TestIssues(t *testing.T) {
	s := serve(t)
	labels := s.h.Labels("proj", access.Viewer{})
	if labels[0].Note != "Issues and patches by mail: proj@forge.example" {
		t.Errorf("labels %+v", labels)
	}
	s.mail(t, "From: Carol <carol@elsewhere.example>\nSubject: Crash on start\nMessage-ID: <c@x>\n\nIt crashes when\nit starts.\n")
	s.wait(t, func() bool {
		l := s.h.Labels("proj", access.Viewer{Admin: true})
		return len(l) > 0 && l[0].Tag == "1 issue, 1 new"
	}, "the issue was counted")

	tab := drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{Admin: true}), "r")
	if v := view(tab); !strings.Contains(v, "#1") || !strings.Contains(v, "Crash on start") || !strings.Contains(v, "unverified") {
		t.Fatalf("the list:\n%s", v)
	}
	tab = drive.Press(tab, "enter")
	if n, ok := tab.(ext.Nester); !ok || !n.Nested() {
		t.Error("an open thread is not Nested: esc would leave the screen")
	}
	v := view(tab)
	for _, want := range []string{"#1 Crash on start", "Reply by mail: proj+1@forge.example", "It crashes when", "unverified"} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q in\n%s", want, v)
		}
	}
	// The admin read it.
	s.wait(t, func() bool { return s.h.Labels("proj", access.Viewer{Admin: true})[0].Tag == "1 issue" }, "it was read")

	tab = drive.Press(tab, "s")
	if v := view(tab); !strings.Contains(v, "closed") || !strings.Contains(v, "Closed.") {
		t.Errorf("closed:\n%s", v)
	}
	tab = drive.Press(tab, "esc")
	if v := view(tab); !strings.Contains(v, "No open issues.") {
		t.Errorf("open issues, after closing:\n%s", v)
	}
	if v := view(drive.Press(tab, "o")); !strings.Contains(v, "Crash on start") {
		t.Errorf("closed issues:\n%s", v)
	}

	// Anyone else reads, and changes nothing.
	tab = drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{}), "r", "o", "enter", "s")
	if v := view(tab); strings.Contains(v, "Reopened.") {
		t.Errorf("reopened by anyone:\n%s", v)
	}
}

// TestThreadMore checks a thread of more messages than a page shows its
// first, m reads the rest, a reload keeps them, and a message too long is
// cut short until f reads it whole.
func TestThreadMore(t *testing.T) {
	s := serve(t)
	s.mail(t, "From: Carol <carol@elsewhere.example>\nSubject: Crash on start\nMessage-ID: <c@x>\n\nIt crashes.\n")
	long := strings.Repeat(strings.Repeat("word ", 12)+"\n", 1000) + "THE END\n"
	s.mail(t, "From: Dan <dan@elsewhere.example>\nSubject: Re: Crash on start\nMessage-ID: <long@x>\nIn-Reply-To: <c@x>\n\n"+long)
	const replies = 60
	for i := range replies {
		s.mail(t, fmt.Sprintf("From: Bob <bob@elsewhere.example>\nSubject: Re: Crash on start\nMessage-ID: <r%d@x>\nIn-Reply-To: <c@x>\n\nReply number %d.\n", i, i))
	}
	s.wait(t, func() bool { return s.h.Labels("proj", access.Viewer{})[0].Tag == "1 issue" }, "the issue was counted")

	tab := drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{}), "r", "enter")
	if !hinted(tab, "f") {
		t.Fatalf("no f, for the long message on screen, in %v", tab.Hints())
	}
	if ok := scrollsTo(tab, "cut short: f reads it whole"); !ok {
		t.Fatal("the long message is not said to be cut short")
	}
	if ok := scrollsTo(tab, "THE END"); ok {
		t.Fatal("the long message, cut short, ends")
	}
	tab = drive.Press(tab, "f")
	if hinted(tab, "f") {
		t.Errorf("read whole, f is still hinted")
	}
	if ok := scrollsTo(tab, "cut short"); ok {
		t.Error("read whole, it is still cut short")
	}
	if ok := scrollsTo(tab, "THE END"); !ok {
		t.Error("the long message, read whole, does not end")
	}
	tab = drive.Press(tab, "G")
	if v := view(tab); !strings.Contains(v, "More messages follow: m reads them.") || strings.Contains(v, fmt.Sprintf("Reply number %d.", replies-1)) {
		t.Fatalf("the first page's end:\n%s", v)
	}
	if !hinted(tab, "m") {
		t.Errorf("no m in %v", tab.Hints())
	}
	tab = drive.Press(tab, "m", "G")
	v := view(tab)
	if !strings.Contains(v, fmt.Sprintf("Reply number %d.", replies-1)) || strings.Contains(v, "More messages follow") {
		t.Fatalf("after m:\n%s", v)
	}
	if v := view(drive.Press(tab, "r", "G")); !strings.Contains(v, fmt.Sprintf("Reply number %d.", replies-1)) {
		t.Errorf("reloaded, the second page is lost:\n%s", v)
	}
	if v := view(drive.Press(tab, "G", "g")); !strings.Contains(v, "It crashes.") {
		t.Errorf("the top:\n%s", v)
	}
	if ok := scrollsTo(tab, "THE END"); !ok {
		t.Error("reloaded, the long message is cut short again")
	}
}

// scrollsTo reports whether paging down the open thread from its top
// brings want on screen.
func scrollsTo(tab ext.Tab, want string) bool {
	tab = drive.Press(tab, "g")
	for range 200 {
		if strings.Contains(view(tab), want) {
			return true
		}
		tab = drive.Press(tab, "pgdown")
	}
	return false
}

// hinted reports whether the tab hints at key.
func hinted(tab ext.Tab, key string) bool {
	for _, h := range tab.Hints() {
		if h.Key == key {
			return true
		}
	}
	return false
}

const patchMail = `From: Bob <bob@elsewhere.example>
Subject: [PATCH master v1 1/1] main: greet the world
Message-ID: <p1@x>

The greeting says whom it greets.
---
 main.go | 2 +-

diff --git a/main.go b/main.go
index 1111111..2222222 100644
--- a/main.go
+++ b/main.go
@@ -1,5 +1,5 @@
 package main
 
 func main() {
-	println("hi")
+	println("hi, world")
 }
`

// diffAsked is the diff tab asks the screen to show (ext.DiffMsg) on key.
func diffAsked(t *testing.T, tab ext.Tab, key string) ext.DiffMsg {
	t.Helper()
	if _, cmd := tab.Update(drive.Key(key)); cmd != nil {
		if d, ok := cmd().(ext.DiffMsg); ok {
			return d
		}
	}
	t.Fatalf("%s asked for no diff", key)
	return ext.DiffMsg{}
}

// diffText is d's files' hunks, as a diff's lines are.
func diffText(d ext.DiffMsg) string {
	var b strings.Builder
	for _, f := range d.Files {
		b.WriteString(f.Path + "\n")
		for _, h := range f.Hunks {
			fmt.Fprintf(&b, "@@ -%d,%d +%d,%d @@\n", h.OldStart+1, h.OldCount, h.NewStart+1, h.NewCount)
			for _, l := range h.Lines {
				b.WriteString([]string{" ", "+", "-"}[l.Op] + l.Text + "\n")
			}
		}
	}
	return b.String()
}

// TestPatches checks a patch is shown as it was sent, and has the screen
// show its diff: whatever the repository has, which is not read.
func TestPatches(t *testing.T) {
	s := serve(t)
	s.mail(t, patchMail)
	s.wait(t, func() bool { return s.h.Labels("proj", access.Viewer{})[0].Tag == "1 patch" }, "the patch was counted")

	tab := drive.Press(tabNamed(t, s.h, "Patches", access.Viewer{}), "r")
	if v := view(tab); !strings.Contains(v, "main: greet the world") || !strings.Contains(v, "1 patch") {
		t.Fatalf("the list:\n%s", v)
	}
	tab = drive.Press(tab, "enter")
	v := view(tab)
	for _, want := range []string{"Versions [v1]", "1 file changed +1 −1", "1/1 main: greet the world"} {
		if !strings.Contains(v, want) {
			t.Errorf("no %q in\n%s", want, v)
		}
	}
	for _, not := range []string{"Target", "Applies", "Applying"} {
		if strings.Contains(v, not) {
			t.Errorf("%q in\n%s", not, v)
		}
	}
	d := diffAsked(t, tab, "d")
	if text := diffText(d); d.Title != "#1 v1 as sent" || !strings.HasPrefix(text, "main.go\n@@ -1,5 +1,5 @@") || !strings.Contains(text, `+	println("hi, world")`) {
		t.Errorf("the diff, %q:\n%s", d.Title, text)
	}
	tab = drive.Press(tab, "p")
	if v := view(tab); !strings.Contains(v, "The greeting says whom it greets.") || !strings.Contains(v, "@@ -1,5 +1,5 @@") {
		t.Errorf("the patches as sent:\n%s", v)
	}
	tab = drive.Press(tab, "p")

	// v2, in reply, changes a line main.go has not: it is shown as sent
	// all the same.
	s.mail(t, strings.NewReplacer("v1", "v2", "<p1@x>", "<p2@x>\nIn-Reply-To: <p1@x>", `println("hi")`, `println("bye")`).Replace(patchMail))
	s.wait(t, func() bool {
		tab = drive.Press(tab, "r")
		return strings.Contains(view(tab), "[v2]")
	}, "v2 came")
	if v := view(tab); !strings.Contains(v, "1 file changed +1 −1") || !strings.Contains(v, "For master") {
		t.Errorf("v2:\n%s", v)
	}
	if d := diffAsked(t, tab, "d"); d.Title != "#1 v2 as sent" || !strings.Contains(diffText(d), `println("bye")`) {
		t.Errorf("v2's diff, %q:\n%s", d.Title, diffText(d))
	}
	if v := view(drive.Press(tab, "[")); !strings.Contains(v, "[v1]") {
		t.Errorf("back to v1:\n%s", v)
	}
}

// TestAddressed checks an address opens a thread on the tab of its kind,
// its patches as sent if it asks for them, which the tab links to; and a
// thread is exported as an mbox, its patches alone if asked for, and an
// issue's are none.
func TestAddressed(t *testing.T) {
	s := serve(t)
	s.mail(t, "From: Carol <carol@elsewhere.example>\nSubject: Crash on start\nMessage-ID: <c@x>\n\nIt crashes.\n")
	s.mail(t, patchMail)
	s.wait(t, func() bool { return s.h.Labels("proj", access.Viewer{})[0].Tag == "1 issue, 1 patch" }, "both were counted")

	goTo := func(title string, it address.Item) (ext.Tab, bool) {
		t.Helper()
		tab, cmd, ok := tabNamed(t, s.h, title, access.Viewer{}).(ext.Linker).Goto(it)
		if !ok {
			t.Fatalf("%s did not take %v", title, it)
		}
		// Its replies, and theirs, to it, but GotoMsg, the screen's.
		var found *bool
		for queue := []tea.Cmd{cmd}; len(queue) > 0; queue = queue[1:] {
			for _, msg := range drive.Replies(queue[0]) {
				if g, ok := msg.(ext.GotoMsg); ok {
					found = &g.Found
					continue
				}
				var next tea.Cmd
				tab, next = tab.Update(msg)
				queue = append(queue, next)
			}
		}
		if found == nil {
			t.Fatalf("%s did not answer Goto(%v)", title, it)
		}
		return tab, *found
	}
	if _, found := goTo("Patches", address.Item{Num: 1}); found {
		t.Error("the patches tab has the issue #1")
	}
	tab, found := goTo("Issues", address.Item{Num: 1})
	if v := view(tab); !found || !strings.Contains(v, "#1 Crash on start") || tab.(ext.Linker).Link() != (address.Item{Num: 1}) {
		t.Errorf("issue #1: found %v, link %v:\n%s", found, tab.(ext.Linker).Link(), v)
	}
	tab, _ = goTo("Issues", address.Item{Num: 1, Patch: true})
	if v := view(tab); !strings.Contains(v, "proj:1 is an issue, not a patch.") {
		t.Errorf("issue #1's patches:\n%s", v)
	}
	tab, found = goTo("Patches", address.Item{Num: 2, Patch: true})
	if v := view(tab); !found || !strings.Contains(v, "The greeting says whom it greets.") || tab.(ext.Linker).Link() != (address.Item{Num: 2, Patch: true}) {
		t.Errorf("patch #2's patches: found %v:\n%s", found, v)
	}
	if _, found := goTo("Issues", address.Item{Num: 9}); found {
		t.Error("the issues tab has #9")
	}

	thread, err := s.h.Export("proj", access.Viewer{}, address.Item{Num: 2})
	if err != nil || !strings.HasPrefix(thread, "From mboxrd@z") || !strings.Contains(thread, "Subject: [PATCH master v1 1/1] main: greet the world") {
		t.Errorf("#2: %v\n%s", err, thread)
	}
	if patches, err := s.h.Export("proj", access.Viewer{}, address.Item{Num: 2, Patch: true}); err != nil || patches != thread {
		t.Errorf("#2's patches, its one message: %v\n%s", err, patches)
	}
	if _, err := s.h.Export("proj", access.Viewer{}, address.Item{Num: 1, Patch: true}); err == nil || err.Error() != "proj:1: an issue, not a patch" {
		t.Errorf("#1's patches: %v", err)
	}
	if _, err := s.h.Export("proj", access.Viewer{}, address.Item{Num: 9}); !errors.Is(err, plugin.ErrNotMine) {
		t.Errorf("#9: %v", err)
	}
}

// TestListScroll checks the list scrolls no more than it must to keep the
// cursor's row in it: up from the bottom, it stays put.
func TestListScroll(t *testing.T) {
	s := serve(t)
	for i := 1; i <= 12; i++ {
		s.mail(t, fmt.Sprintf("From: A <a@elsewhere.example>\nSubject: Issue %d\nMessage-ID: <i%d@x>\n\nx\n", i, i))
	}
	s.wait(t, func() bool { return s.h.Labels("proj", access.Viewer{})[0].Tag == "12 issues" }, "the issues were counted")
	tab := drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{}).SetSize(120, 8), "r", "G")
	first := func() string {
		for _, l := range strings.Split(view(tab), "\n") {
			if f := strings.Fields(strings.TrimPrefix(l, ">")); len(f) > 0 && strings.HasPrefix(f[0], "#") {
				return f[0]
			}
		}
		return ""
	}
	if got := first(); got != "#6" {
		t.Fatalf("at the bottom, the first row is %s:\n%s", got, view(tab))
	}
	if tab = drive.Press(tab, "k"); first() != "#6" {
		t.Errorf("up from the bottom, the first row is %s:\n%s", first(), view(tab))
	}
	if tab = drive.Press(tab, "k", "k", "k", "k", "k", "k"); first() != "#8" {
		t.Errorf("at the top of the view, the first row is %s:\n%s", first(), view(tab))
	}
}

// TestPages checks a list reads its next page as the cursor nears its end,
// all it has read again as it is reloaded, and from its first page as its
// filter changes.
func TestPages(t *testing.T) {
	agent.SetPageSize(t, 3)
	s := serve(t)
	send := func(n int) {
		s.mail(t, fmt.Sprintf("From: A <a@elsewhere.example>\nSubject: Issue %d\nMessage-ID: <%d@x>\n\nx\n", n, n))
	}
	for n := 1; n <= 7; n++ {
		send(n)
	}
	// Two rows fit: read 7 6 5 at first, 4 3 2 as the cursor is on 6, and
	// 1 as it is on 2.
	tab := tabNamed(t, s.h, "Issues", access.Viewer{}).SetSize(120, 4)
	at := func(step, want string) {
		t.Helper()
		if v := view(tab); !strings.Contains(v, want) {
			t.Errorf("%s, not at %q:\n%s", step, want, v)
		}
	}
	tab = drive.Press(tab, "r", "j", "G", "G")
	at("at its end", "> #1 ")
	// Read again, as many as it had: on the seventh still.
	send(8)
	tab = drive.Press(tab, "r")
	at("reloaded", "> #2 ")
	tab = drive.Press(tab, "o")
	at("closed", "No closed issues.")
	tab = drive.Press(tab, "o", "G")
	at("all, at the end of its first page", "> #6 ")
	// Taller than a page: read until it is filled.
	tab = drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{}).SetSize(120, 10), "r")
	at("taller", "#1 ")
}

// TestTabWakes checks a tab waits for the daemon's events, and is woken by
// one of its kind: no reading every while, nor for another kind's.
func TestTabWakes(t *testing.T) {
	s := serve(t)
	tab := tabNamed(t, s.h, "Issues", access.Viewer{})
	tab, cmd := tab.Update(tab.Init()())
	batch, ok := cmd().(tea.BatchMsg)
	if !ok || len(batch) != 2 {
		t.Fatalf("a change's commands: %T", cmd())
	}
	wait, load := batch[0], batch[1]
	tab, _ = tab.Update(load())
	if v := view(tab); !strings.Contains(v, "No open issues.") {
		t.Fatalf("before:\n%s", v)
	}
	woke := make(chan tea.Msg, 1)
	go func() { woke <- wait() }()
	select {
	case msg := <-woke:
		t.Fatalf("woken before any mail: %#v", msg)
	default:
	}
	// The plugin says its labels changed once it has told the patches'
	// tabs: by then, this one would have been woken as well.
	if !s.h.Relabeled(func() { s.mail(t, patchMail) }) {
		t.Fatal("the patch was not told of")
	}
	if tag := s.h.Labels("proj", access.Viewer{})[0].Tag; tag != "1 patch" {
		t.Fatalf("the patch was not counted: %q", tag)
	}
	select {
	case msg := <-woke:
		t.Fatalf("woken by a patch: %#v", msg)
	case <-time.After(50 * time.Millisecond):
	}
	s.mail(t, "From: A <a@elsewhere.example>\nSubject: Woken\nMessage-ID: <w@x>\n\nx\n")
	var msg tea.Msg
	select {
	case msg = <-woke:
	case <-time.After(10 * time.Second):
		t.Fatal("not woken by the mail")
	}
	tab, cmd = tab.Update(msg)
	tab, _ = tab.Update(cmd().(tea.BatchMsg)[1]())
	if v := view(tab); !strings.Contains(v, "Woken") {
		t.Errorf("after:\n%s", v)
	}
}

// TestRenamed checks a RenamedMsg updates the address a tab shows: the
// repository's Path is the same, so what it asks for still holds, but its
// name, which its address is of, changed.
func TestRenamed(t *testing.T) {
	s := serve(t)
	tab := drive.Press(tabNamed(t, s.h, "Issues", access.Viewer{}), "r")
	if v := view(tab); !strings.Contains(v, "mail proj@forge.example to open one") {
		t.Fatalf("the address before the rename:\n%s", v)
	}
	tab, _ = tab.Update(ext.RenamedMsg{Repo: metadata.Repo{Name: "renamed", Path: "proj.git"}})
	tab = drive.Press(tab, "r")
	if v := view(tab); !strings.Contains(v, "mail renamed@forge.example to open one") {
		t.Errorf("the address after the rename:\n%s", v)
	}
}

// TestAccepts checks what a repository takes is read and set in its
// Mail section, and said where it is mailed: its note, and its tabs, each
// shown while it takes their kind.
func TestAccepts(t *testing.T) {
	s := serve(t)
	admin := access.Viewer{Admin: true}
	note := func() string {
		for _, l := range s.h.Labels("proj", access.Viewer{}) {
			if l.Note != "" {
				return l.Note
			}
		}
		return ""
	}
	opens := func(title string) bool {
		return strings.Contains(view(tabNamed(t, s.h, title, admin)), "mail proj@forge.example to open one")
	}
	for _, c := range []struct {
		name, note      string
		issues, patches bool
	}{
		{"Issues only", "Issues by mail: proj@forge.example", true, false},
		{"Closed", "", false, false},
		{"Issues and patches", "Issues and patches by mail: proj@forge.example", true, true},
	} {
		if !s.h.Relabeled(func() { setAccepts(t, s.h, c.name) }) {
			t.Errorf("%s: not relabelled", c.name)
		}
		if v := view(mailSection(t, s.h)); !strings.HasPrefix(v, c.name+"\n") {
			t.Errorf("%s: read as\n%s", c.name, v)
		}
		if got := note(); got != c.note {
			t.Errorf("%s: note %q, want %q", c.name, got, c.note)
		}
		if opens("Issues") != c.issues || opens("Patches") != c.patches {
			t.Errorf("%s: the tabs say mail opens issues %v, patches %v", c.name, opens("Issues"), opens("Patches"))
		}
		// With no thread open, a tab is shown to anyone or no one.
		for _, v := range []access.Viewer{{}, admin} {
			if hidden(t, s.h, "Issues", v) == c.issues || hidden(t, s.h, "Patches", v) == c.patches {
				t.Errorf("%s: for %+v, Issues hidden %v, Patches hidden %v", c.name, v, hidden(t, s.h, "Issues", v), hidden(t, s.h, "Patches", v))
			}
		}
	}
}

// TestHiddenWithOpen checks a tab of a kind a repository does not take is
// shown to the admin alone, while a thread of it is open.
func TestHiddenWithOpen(t *testing.T) {
	s := serve(t)
	admin := access.Viewer{Admin: true}
	s.mail(t, "From: A <a@elsewhere.example>\nSubject: Open\nMessage-ID: <o@x>\n\nx\n")
	setAccepts(t, s.h, "Closed")
	s.wait(t, func() bool { return !hidden(t, s.h, "Issues", admin) }, "the issue was counted")
	if !hidden(t, s.h, "Issues", access.Viewer{}) || !hidden(t, s.h, "Patches", admin) {
		t.Errorf("Issues hidden from anyone %v, Patches from the admin %v", hidden(t, s.h, "Issues", access.Viewer{}), hidden(t, s.h, "Patches", admin))
	}
}

// TestMailSection checks the Mail section shows what proj takes and what
// that means; that selected, ←/→ switch it, typing until it is saved,
// esc taking it back, enter saving it; and that left, it is as saved.
func TestMailSection(t *testing.T) {
	s := serve(t)
	sec := mailSection(t, s.h)
	if v := view(sec); v != "Issues and patches\nIssues and patches are taken by mail." || len(sec.Hints()) != 1 {
		t.Fatalf("read:\n%s", v)
	}
	sec = drive.Send(sec, tea.Msg(ext.SelectMsg{Selected: true}))
	sec = drive.Press(sec, "right")
	if v := view(sec); !sec.Typing() || !strings.HasPrefix(v, "‹ Closed ›  (was Issues and patches)\nNothing new is taken") {
		t.Errorf("right: typing %v:\n%s", sec.Typing(), v)
	}
	if sec = drive.Press(sec, "esc"); sec.Typing() || !strings.HasPrefix(view(sec), "‹ Issues and patches ›\n") {
		t.Errorf("esc: typing %v:\n%s", sec.Typing(), view(sec))
	}
	sec = drive.Press(sec, "left", "left")
	sec = drive.Send(sec, tea.Msg(ext.SelectMsg{}))
	if v := view(sec); sec.Typing() || !strings.HasPrefix(v, "Issues and patches\n") {
		t.Errorf("left unsaved: typing %v:\n%s", sec.Typing(), v)
	}
	sec = drive.Send(sec, tea.Msg(ext.SelectMsg{Selected: true}))
	sec = drive.Press(sec, "left", "enter")
	if v := view(mailSection(t, s.h)); sec.Typing() || !strings.HasPrefix(v, "Issues only\n") {
		t.Errorf("saved: typing %v, read again:\n%s", sec.Typing(), v)
	}
}

// TestIssuesOnScreen checks the Issues tab works on the screen a session
// opens, not only on its own: it is in the tab bar, its replies reach it
// there, a mail that comes shows in it, and esc out of a thread steps back
// to the list, not off the screen.
func TestIssuesOnScreen(t *testing.T) {
	s := serve(t)
	s.mail(t, "From: Carol <carol@elsewhere.example>\nSubject: Crash on start\nMessage-ID: <c@x>\n\nIt crashes when\nit starts.\n")
	s.wait(t, func() bool {
		l := s.h.Labels("proj", access.Viewer{})
		return len(l) > 0 && strings.HasPrefix(l[0].Tag, "1 issue")
	}, "the issue was counted")

	l := s.h.Screen("proj", access.Viewer{Admin: true}, 120, 40)
	shows := func(want ...string) func(string) bool {
		return func(v string) bool {
			for _, w := range want {
				if !strings.Contains(v, w) {
					return false
				}
			}
			return true
		}
	}
	until := func(what string, ok func(string) bool) {
		t.Helper()
		if !l.Until(ok, 10*time.Second) {
			t.Fatalf("waited in vain until %s:\n%s", what, l.View())
		}
	}
	until("the screen has loaded, Issues in its tab bar", shows("README    Code    History    Issues    Patches", "now with docs"))
	l.Press("tab", "tab", "tab")
	until("the Issues tab lists the issue", shows("#1", "Crash on start"))

	s.mail(t, "From: Dan <dan@elsewhere.example>\nSubject: Slow to stop\nMessage-ID: <d@x>\n\nIt is slow.\n")
	until("the new issue shows", shows("#2", "Slow to stop", "Crash on start"))

	l.Press("j")
	l.Press("enter")
	until("the thread is shown", shows("Reply by mail: proj+1@forge.example", "It crashes when"))
	l.Press("esc")
	until("esc steps back to the list", func(v string) bool {
		return shows("Crash on start", "Slow to stop")(v) && !strings.Contains(v, "Reply by mail")
	})
	if l.Left() {
		t.Fatal("esc out of a thread left the screen")
	}
	l.Press("esc")
	if !l.Until(func(string) bool { return l.Left() }, 10*time.Second) {
		t.Error("esc on the list did not leave the screen")
	}
}
