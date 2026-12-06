// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mirror

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strconv"
	"strings"
	"time"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/text"
	"github.com/onee-only/sshtash/plugin/tui"
	"github.com/onee-only/sshtash/plugin/tui/cursor"
	tuijob "github.com/onee-only/sshtash/plugin/tui/job"
)

// checkTimeout is how long a remote is given to answer a check.
const checkTimeout = 30 * time.Second

// tabs is the Mirror tab, the admin's, to set the mirrors. Anyone else
// sees what a repository is a mirror of by its name (see labels).
func (m *Mirror) tabs(ctx context.Context, tc tui.TabContext) []tui.Tab {
	if !tc.Viewer.Admin {
		return nil
	}
	t := &tab{m: m, ctx: ctx, repo: tc.Repo, theme: tc.Theme}
	t.reload() // shown at once; read again as it starts waiting (Init)
	return []tui.Tab{t.value()}
}

// tab is the Mirror tab's state; Tab is it as a value.
type tab struct {
	m             *Mirror
	ctx           context.Context
	repo          api.Repo
	theme         tui.Theme
	width, height int

	ms      Mirrors
	pending map[string]Pending
	loadErr error

	cursor  int    // 0 for the pull mirror's row, i+1 for push mirror i
	note    string // the last action's outcome
	confirm bool   // x was pressed: y removes the row's mirror

	form *form
}

// Tab is the tab, a value.
type Tab struct{ t tab }

func (t *tab) value() Tab { return Tab{t: *t} }

// changedMsg: the mirrors changed, or may have (see tui.Signal).
type changedMsg struct{}

// Init has the tab read, and wait for changes, as for a change.
func (v Tab) Init() tea.Cmd { return func() tea.Msg { return changedMsg{} } }
func (v Tab) Title() string { return "Mirror" }
func (v Tab) SetSize(width, height int) tui.Tab {
	v.t.width, v.t.height = width, height
	return v
}

// Typing is a form open, or a removal to confirm: the tab has every key.
func (v Tab) Typing() bool      { return v.t.form != nil || v.t.confirm }
func (v Tab) View() string      { return v.t.view() }
func (v Tab) Hints() []tui.Hint { return v.t.hints() }

func (v Tab) Update(msg tea.Msg) (tui.Tab, tea.Cmd) {
	t := v.t
	if t.form != nil {
		// A copy, of this tab: the old value keeps its own.
		f := *t.form
		f.t, t.form = &t, &f
	}
	var cmd tea.Cmd
	switch msg := msg.(type) {
	case changedMsg:
		// Waiting first, then reading: no change is missed.
		cmd = t.m.store.changed.Wait(t.ctx, changedMsg{})
		t.reload()
	case checkedMsg:
		if t.form != nil && t.form.checking.Is(msg.id) {
			t.form.checked(msg)
		}
	case tea.KeyPressMsg:
		if t.form != nil {
			cmd = t.formKey(msg)
		} else {
			cmd = t.listKey(msg)
		}
	case tea.PasteMsg:
		if t.form != nil {
			cmd = t.form.input(msg)
		}
	}
	return t.value(), cmd
}

// reload reads the mirrors, and how they went.
func (t *tab) reload() {
	t.ms, t.loadErr = t.m.store.mirrors(t.repo.Path)
	pending, err := t.m.store.pending()
	t.loadErr = errors.Join(t.loadErr, err)
	t.pending = map[string]Pending{}
	for _, p := range pending {
		t.pending[p.Host] = p
	}
	t.cursor = min(t.cursor, len(t.ms.Pushes))
}

// selected is the row's mirror: its job, URL, credential and state; ok is
// false for the pull row of a repository that is no mirror.
func (t *tab) selected() (j job, url, cred string, st State, ok bool) {
	if t.cursor == 0 {
		if t.ms.Pull == nil {
			return job{}, "", "", State{}, false
		}
		return job{id: t.repo.Path}, t.ms.Pull.URL, t.ms.Pull.Credential, t.ms.PullState, true
	}
	p := t.ms.Pushes[t.cursor-1]
	return job{id: t.repo.Path, push: p.ID}, p.URL, p.Credential, t.ms.States[p.ID], true
}

func (t *tab) listKey(msg tea.KeyPressMsg) tea.Cmd {
	key := msg.String()
	if t.confirm {
		t.confirm = false
		if key != "y" {
			t.note = "Kept."
			return nil
		}
		j, _, _, _, ok := t.selected()
		if !ok {
			return nil
		}
		var err error
		if j.push == "" {
			err = t.m.store.removePull(j.id)
		} else {
			err = t.m.store.removePush(j.id, j.push)
		}
		t.note = "Removed."
		if err != nil {
			t.note = "Could not remove it: " + err.Error()
		}
		t.reload()
		return nil
	}
	t.note = ""
	j, _, cred, st, ok := t.selected()
	switch key {
	case "a":
		return t.open(false)
	case "m":
		return t.open(true)
	case "x":
		if ok {
			t.confirm = true
		}
	case "s":
		if ok {
			t.note = "Syncing…"
			if !t.m.syncNow(j) {
				t.note = "Mirrors sync while sshtash serves."
			}
		}
	case "t":
		if ok && st.Unknown != "" {
			t.note = "Trusted " + st.Unknown + "."
			if err := t.m.trust(j.id, st.Unknown, t.pending[st.Unknown].Fingerprint); err != nil {
				t.note = "Could not trust it: " + err.Error()
			}
			t.reload()
		}
	case "p":
		if ok && cred != "" {
			line, err := t.m.publicKey(cred)
			if err != nil {
				t.note = "No public key: " + err.Error()
				return nil
			}
			t.note = "Copied the public key of " + cred + "."
			return tea.SetClipboard(line)
		}
	default:
		// The pull's row, then the pushes'.
		t.cursor, _ = cursor.Move(key, t.cursor, len(t.ms.Pushes)+1, t.height-2)
	}
	return nil
}

func (t *tab) hints() []tui.Hint {
	if t.form != nil {
		return t.form.hints()
	}
	if t.confirm {
		return []tui.Hint{tui.Bind("y", "remove"), tui.Bind("any", "keep")}
	}
	hints := []tui.Hint{tui.Bind("↑/↓", "select"), tui.Bind("a", "add push mirror"), tui.Bind("m", "mirror of")}
	if _, _, cred, st, ok := t.selected(); ok {
		hints = append(hints, tui.Bind("s", "sync"), tui.Bind("x", "remove"))
		if st.Unknown != "" {
			hints = append(hints, tui.Bind("t", "trust host"))
		}
		if c, ok := t.m.conf.Credentials[cred]; ok && c.SSHKey != "" {
			hints = append(hints, tui.Bind("p", "copy key"))
		}
	}
	return hints
}

// view draws the tab: as much of it as fits, the selected mirror always
// shown, and the last action's outcome under it.
func (t *tab) view() string {
	th := t.theme
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	if t.loadErr != nil {
		line(th.Delete.Render("Could not read the mirrors: " + t.loadErr.Error()))
	}
	if t.form != nil {
		t.form.view(&b, th)
		return b.String()
	}

	// The lines each row's mirror takes, to keep the selected one shown.
	var spans [][2]int
	lines := func() int { return strings.Count(b.String(), "\n") }
	span := func(draw func()) {
		start := lines()
		draw()
		spans = append(spans, [2]int{start, lines()})
	}
	line(th.Subject.Render("Mirror of"))
	if p := t.ms.Pull; p != nil {
		every := "every " + time.Duration(t.m.conf.Interval).String()
		if p.Interval > 0 {
			every = "every " + time.Duration(p.Interval).String()
		}
		span(func() { t.row(&b, 0, p.URL, p.Credential, every, t.ms.PullState) })
	} else {
		span(func() {
			t.marker(&b, 0)
			line(th.Note.Render("Not a mirror. m makes it a mirror of a remote."))
		})
	}
	line("")
	line(th.Subject.Render("Push mirrors"))
	if len(t.ms.Pushes) == 0 {
		line("  " + th.Note.Render("None. a adds one: the repository is pushed to it as it changes."))
	}
	for i, p := range t.ms.Pushes {
		mode := "mirror"
		if p.Keep {
			mode = "keep divergent"
		}
		span(func() { t.row(&b, i+1, p.URL, p.Credential, mode, t.ms.States[p.ID]) })
	}

	var foot []string
	if t.confirm {
		_, url, _, _, _ := t.selected()
		foot = []string{"", th.Delete.Render("Remove the mirror " + url + "? y removes it; nothing at the remote changes.")}
	} else if t.note != "" {
		foot = []string{"", th.Note.Render(t.note)}
	}
	body := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	return strings.Join(append(t.window(body, spans[min(t.cursor, len(spans)-1)], len(foot)), foot...), "\n")
}

// window is the lines of body that fit over reserved lines: from the top,
// as far down as the selected lines, sel, need. What is left out is said,
// a line above and below.
func (t *tab) window(body []string, sel [2]int, reserved int) []string {
	room := max(t.height-reserved, 3)
	if t.height <= 0 || len(body) <= room {
		return body
	}
	for off := 0; ; off++ {
		shown := room
		if off > 0 {
			shown-- // "↑ more"
		}
		below := off+shown < len(body)
		if below {
			shown-- // "↓ more"
		}
		if sel[1] > off+shown && off < sel[0] {
			continue
		}
		var out []string
		if off > 0 {
			out = append(out, t.theme.Note.Render(fmt.Sprintf("  ↑ %d more", off)))
		}
		out = append(out, body[off:min(off+shown, len(body))]...)
		if below {
			out = append(out, t.theme.Note.Render(fmt.Sprintf("  ↓ %d more", len(body)-off-shown)))
		}
		return out
	}
}

func (t *tab) marker(b *strings.Builder, row int) {
	if row == t.cursor {
		b.WriteString(t.theme.Cursor.Render(">") + " ")
	} else {
		b.WriteString("  ")
	}
}

// row draws a mirror: its URL, credential and mode, and how it went.
func (t *tab) row(b *strings.Builder, i int, url, cred, mode string, st State) {
	th := t.theme
	t.marker(b, i)
	if cred == "" {
		cred = "no credential"
	}
	parts := []string{url, th.Note.Render(cred)}
	if mode != "" {
		parts = append(parts, th.Note.Render(mode))
	}
	b.WriteString(strings.Join(parts, th.Note.Render(" · ")) + "\n")
	now := t.m.now()
	var status string
	switch {
	case st.LastTry.IsZero():
		status = th.Note.Render("Not synced yet.")
	case st.failing():
		status = th.Delete.Render("Failed " + text.Ago(now, st.LastTry) + ": " + text.FirstLine(st.Err))
		if !st.LastOK.IsZero() {
			status += th.Note.Render(" (last synced " + text.Ago(now, st.LastOK) + ")")
		}
		if !st.NextTry.IsZero() {
			status += th.Note.Render("; tried again " + until(now, st.NextTry))
		}
	default:
		status = th.Add.Render("Synced " + text.Ago(now, st.LastOK))
		if st.Note != "" {
			status += th.Note.Render(": " + st.Note)
		}
	}
	b.WriteString("    " + status + "\n")
	for _, r := range st.Refs {
		if r.Err != "" {
			b.WriteString("    " + th.Delete.Render(r.Name+": "+r.Err) + "\n")
		}
	}
	if p, ok := t.pending[st.Unknown]; ok && st.Unknown != "" {
		b.WriteString("    " + th.Note.Render(fmt.Sprintf("%s offers the key %s: t trusts it, if it is the host's.", p.Host, p.Fingerprint)) + "\n")
	}
}

func until(now, t time.Time) string {
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "now"
	case d < time.Minute:
		return "in under a minute"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes()))
	}
	return fmt.Sprintf("in %dh", int(d.Hours()))
}

// form is a mirror being added: a push mirror, or the pull mirror. Its
// fields, by index: 0 the URL and 1 the credential for both; then, for a
// push mirror, 2 the mode; for a pull mirror, 2 the interval's number and 3
// its unit, and 4 the repository's name to confirm, if one is wanted.
type form struct {
	t    *tab
	pull bool

	field int
	url   textinput.Model
	cred  string // "" for none
	keep  bool
	every textinput.Model // the pull interval's number, "" for the plugin's
	unit  int             // index into intervalUnits

	checking tuijob.Job  // the check of the inputs as they are, until it is back
	result   *checkedMsg // that check, once it is back
	name     textinput.Model
}

// intervalUnit is a unit a pull interval is set in.
type intervalUnit struct {
	name string
	size time.Duration
}

var intervalUnits = []intervalUnit{
	{"minutes", time.Minute},
	{"hours", time.Hour},
	{"days", 24 * time.Hour},
	{"weeks", 7 * 24 * time.Hour},
}

// checkedMsg is a check of a remote: how many branches and tags it has,
// and this repository.
type checkedMsg struct {
	id            uint64 // the check's job
	remote, local int
	err           error
}

func (t *tab) open(pull bool) tea.Cmd {
	f := &form{t: t, pull: pull, url: input(), name: input(), every: input(), unit: 1}
	f.every.CharLimit = 6
	f.every.Validate = digits
	if pull && t.ms.Pull != nil {
		f.url.SetValue(t.ms.Pull.URL)
		f.cred = t.ms.Pull.Credential
		f.setInterval(time.Duration(t.ms.Pull.Interval))
	}
	f.url.SetWidth(max(t.width-4, 10))
	f.every.SetWidth(8)
	t.form, t.note = f, ""
	return f.url.Focus()
}

// setInterval sets the number and unit from d, in the largest unit it is a
// whole number of; the number stays empty for d of zero (the plugin's).
func (f *form) setInterval(d time.Duration) {
	if d <= 0 {
		return
	}
	f.unit = 0
	for i, u := range intervalUnits {
		if d%u.size == 0 {
			f.unit = i
		}
	}
	f.every.SetValue(strconv.FormatInt(int64(d/intervalUnits[f.unit].size), 10))
}

// interval is the pull interval the form is set to, 0 for the plugin's.
func (f *form) interval() time.Duration {
	n, err := strconv.ParseInt(strings.TrimSpace(f.every.Value()), 10, 64)
	if err != nil || n <= 0 {
		return 0
	}
	return time.Duration(n) * intervalUnits[f.unit].size
}

func input() textinput.Model {
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = 2048
	is := in.Styles()
	is.Cursor.Blink = false // as sshtash's own inputs
	in.SetStyles(is)
	return in
}

// digits rejects anything but digits, so the interval's number is one.
func digits(s string) error {
	for _, r := range s {
		if r < '0' || r > '9' {
			return errors.New("digits only")
		}
	}
	return nil
}

// offered is the credentials the URL's host may be given, "" (none) first.
func (f *form) offered() []string {
	creds := []string{""}
	if end, err := f.t.m.host.ParseRemoteURL(strings.TrimSpace(f.url.Value())); err == nil {
		creds = append(creds, f.t.m.conf.offered(end.Host)...)
	}
	return creds
}

// problem is what is wrong with the inputs, "" if nothing is.
func (f *form) problem() string {
	raw := strings.TrimSpace(f.url.Value())
	if raw == "" {
		return "A URL: https://host/path, ssh://user@host/path or user@host:path."
	}
	end, err := f.t.m.host.ParseRemoteURL(raw)
	if err != nil {
		return strings.TrimPrefix(err.Error(), "git: ")
	}
	switch {
	case !slices.Contains(f.offered(), f.cred):
		return "The credential " + f.cred + " is not offered to " + end.Host + "."
	case end.Scheme == "ssh" && f.cred == "":
		return "ssh needs a credential with an ssh_key offered to " + end.Host + "."
	case end.Scheme == "http" && f.cred != "":
		return "Credentials are not sent over plain http."
	case f.pull && f.interval() > 0 && f.interval() < minInterval:
		return fmt.Sprintf("The interval is under %v: a remote is not asked more often.", minInterval)
	}
	return ""
}

// edited is the inputs changed: the check is of other ones.
func (f *form) edited() {
	f.checking.Stop()
	f.result = nil
	if f.field == 4 {
		f.field = 0
	}
}

func (f *form) fields() int {
	switch {
	case f.result != nil && f.needsName():
		return 5
	case f.pull:
		return 4
	}
	return 3
}

// needsName reports whether saving needs the repository's name typed: a
// pull mirror of a repository that has branches or tags, which it loses.
func (f *form) needsName() bool { return f.pull && f.result != nil && f.result.local > 0 }

func (t *tab) formKey(msg tea.KeyPressMsg) tea.Cmd {
	f := t.form
	switch msg.String() {
	case "esc":
		f.checking.Stop()
		t.form = nil
		return nil
	case "tab", "down":
		return f.focus((f.field + 1) % f.fields())
	case "shift+tab", "up":
		return f.focus((f.field - 1 + f.fields()) % f.fields())
	case "enter":
		return f.enter()
	case "ctrl+t":
		if host, fingerprint := f.unknownHost(); host != "" && !f.checking.Running() {
			if err := t.m.trust(t.repo.Path, host, fingerprint); err != nil {
				t.note = "Could not trust it: " + err.Error()
				return nil
			}
			t.note = "Trusted " + host + "."
			return f.check()
		}
		return nil
	case "left", "right":
		step := map[string]int{"left": -1, "right": 1}[msg.String()]
		switch {
		case f.field == 1:
			creds := f.offered()
			i := slices.Index(creds, f.cred)
			f.cred = creds[(i+step+len(creds))%len(creds)]
			f.edited()
			return nil
		case f.field == 2 && !f.pull:
			f.keep = !f.keep
			f.edited()
			return nil
		case f.field == 3 && f.pull:
			f.unit = (f.unit + step + len(intervalUnits)) % len(intervalUnits)
			f.edited()
			return nil
		}
	}
	return f.input(msg)
}

// input hands msg to the input focused.
func (f *form) input(msg tea.Msg) tea.Cmd {
	var cmd tea.Cmd
	switch f.field {
	case 0:
		before := f.url.Value()
		f.url, cmd = f.url.Update(msg)
		if f.url.Value() != before {
			f.edited()
			if !slices.Contains(f.offered(), f.cred) {
				f.cred = ""
			}
			if creds := f.offered(); f.cred == "" && len(creds) == 2 {
				f.cred = creds[1] // the one offered
			}
		}
	case 2:
		if f.pull {
			before := f.every.Value()
			f.every, cmd = f.every.Update(msg)
			if f.every.Value() != before {
				f.edited()
			}
		}
	case 4:
		f.name, cmd = f.name.Update(msg)
	}
	return cmd
}

func (f *form) focus(field int) tea.Cmd {
	f.field = field
	f.url.Blur()
	f.name.Blur()
	f.every.Blur()
	switch {
	case field == 0:
		return f.url.Focus()
	case field == 2 && f.pull:
		return f.every.Focus()
	case field == 4:
		return f.name.Focus()
	}
	return nil
}

// enter checks the remote; once checked, saves the mirror.
func (f *form) enter() tea.Cmd {
	t := f.t
	if p := f.problem(); p != "" || f.checking.Running() {
		return nil
	}
	// A mirror is saved only of a remote that answers: enter checks it
	// again until it does.
	if f.result == nil || f.result.err != nil {
		return f.check()
	}
	if f.needsName() && f.name.Value() != t.repo.Name {
		t.note = ""
		return f.focus(4)
	}
	url := strings.TrimSpace(f.url.Value())
	var err error
	if f.pull {
		err = t.m.store.setPull(t.repo.Path, Pull{URL: url, Credential: f.cred, Interval: api.Duration(f.interval())})
		t.m.syncNow(job{id: t.repo.Path})
		t.cursor = 0
	} else {
		var p Push
		p, err = t.m.store.addPush(t.repo.Path, Push{URL: url, Credential: f.cred, Keep: f.keep}, t.m.now())
		t.m.syncNow(job{id: t.repo.Path, push: p.ID})
	}
	t.form, t.note = nil, "Saved."
	if !t.m.syncing {
		t.note = "Saved: it syncs once sshtash serves."
	}
	if err != nil {
		t.note = "Could not save it: " + err.Error()
	}
	t.reload()
	t.cursor = map[bool]int{true: 0, false: len(t.ms.Pushes)}[f.pull]
	return nil
}

// check asks the remote what it has, and counts this repository's.
func (f *form) check() tea.Cmd {
	f.checking.Stop()
	var ctx context.Context
	f.checking, ctx = tuijob.Start(f.t.ctx)
	m, id, asked := f.t.m, f.t.repo.Path, f.checking.ID()
	url, cred := strings.TrimSpace(f.url.Value()), f.cred
	return func() tea.Msg {
		ctx, cancel := context.WithTimeout(ctx, checkTimeout)
		defer cancel()
		msg := checkedMsg{id: asked}
		rem, err := m.remote(url, cred)
		if err != nil {
			msg.err = err
			return msg
		}
		refs, err := m.host.LsRemote(ctx, rem)
		msg.err = err
		for _, r := range refs {
			if r.Hash != "" && (strings.HasPrefix(r.Name, "refs/heads/") || strings.HasPrefix(r.Name, "refs/tags/")) {
				msg.remote++
			}
		}
		if r, err := m.host.Open(ctx, id); err == nil {
			if local, err := r.Refs(ctx); err == nil {
				for name := range local {
					if strings.HasPrefix(name, "refs/heads/") || strings.HasPrefix(name, "refs/tags/") {
						msg.local++
					}
				}
			}
		}
		return msg
	}
}

func (f *form) checked(msg checkedMsg) {
	f.checking.Stop()
	f.result = &msg
	if unknown := (*api.UnknownHostError)(nil); errors.As(msg.err, &unknown) {
		// Waiting to be trusted: ctrl+t trusts it.
		_ = f.t.m.store.setPending(Pending{Host: unknown.Host, Fingerprint: unknown.Fingerprint, Line: unknown.Line, Seen: f.t.m.now()})
	}
}

// unknownHost is the host the check met and does not know, if it did, and
// the fingerprint of the key it offered.
func (f *form) unknownHost() (host, fingerprint string) {
	if f.result == nil {
		return "", ""
	}
	var unknown *api.UnknownHostError
	if errors.As(f.result.err, &unknown) {
		return unknown.Host, unknown.Fingerprint
	}
	return "", ""
}

func (f *form) hints() []tui.Hint {
	enter := "check"
	if f.result != nil {
		enter = "save"
		if f.result.err != nil {
			enter = "check again"
		}
	}
	hints := []tui.Hint{tui.Bind("enter", enter)}
	if host, _ := f.unknownHost(); host != "" {
		hints = append(hints, tui.Bind("ctrl+t", "trust host"))
	}
	hints = append(hints, tui.Bind("tab", "next"))
	if f.field == 1 || (f.field == 2 && !f.pull) || (f.field == 3 && f.pull) {
		hints = append(hints, tui.Bind("←/→", "choose"))
	}
	return append(hints, tui.Bind("esc", "cancel"))
}

func (f *form) view(b *strings.Builder, th tui.Theme) {
	line := func(s string) { b.WriteString(s + "\n") }
	label := func(field int, s string) string {
		if f.field == field {
			return th.Cursor.Render("> ") + th.Subject.Render(s)
		}
		return "  " + th.Note.Render(s)
	}
	if f.pull {
		line(th.Subject.Render("Make this repository a mirror of a remote"))
		line(th.Note.Render("It is fetched from every interval, its branches and tags made the remote's, and pushes to it are refused."))
	} else {
		line(th.Subject.Render("Add a push mirror"))
		line(th.Note.Render("The repository's branches and tags are pushed to it as they change."))
	}
	line("")
	line(label(0, "URL"))
	line("  " + f.url.View())
	if p := f.problem(); p != "" && f.url.Value() != "" {
		line("  " + th.Delete.Render(p))
	}
	cred := f.cred
	if cred == "" {
		cred = "none"
	}
	line(label(1, "Credential"))
	line("  ‹ " + cred + " ›" + th.Note.Render(fmt.Sprintf("  (%d offered to this host)", len(f.offered())-1)))
	if f.pull {
		line(label(2, "Interval"))
		line("  " + f.every.View() + " ‹ " + intervalUnits[f.unit].name + " ›" +
			th.Note.Render("  (empty for the plugin's)"))
	} else {
		mode := "mirror: forced, and what the remote has besides deleted, as git push --mirror"
		if f.keep {
			mode = "keep divergent: what has moved elsewhere at the remote is left, and what it has besides"
		}
		line(label(2, "Mode"))
		line("  ‹ " + mode + " ›")
	}
	line("")
	switch r := f.result; {
	case f.checking.Running():
		line(th.Note.Render("Checking the remote…"))
	case r == nil:
		line(th.Note.Render("enter checks the remote before saving."))
	default:
		var unknown *api.UnknownHostError
		switch {
		case errors.As(r.err, &unknown):
			line(th.Delete.Render(fmt.Sprintf("%s is an unknown host, with the key %s.", unknown.Host, unknown.Fingerprint)))
			line(th.Note.Render("ctrl+t trusts it and checks again; nothing is saved until then."))
		case r.err != nil:
			line(th.Delete.Render("The remote did not answer: " + text.FirstLine(r.err.Error())))
			line(th.Note.Render("A mirror of a remote that does not answer is not saved: enter checks again."))
		case f.pull && r.remote == 0:
			line(th.Note.Render("The remote is empty: nothing is fetched until it has branches or tags."))
		case f.pull:
			line(th.Add.Render("The remote has " + refCount(r.remote) + "."))
		case !f.keep && r.remote > 0:
			line(th.Delete.Render("The remote has " + refCount(r.remote) + ": what this repository does not have is deleted, the rest forced."))
		default:
			line(th.Add.Render("The remote has " + refCount(r.remote) + "."))
		}
		if f.needsName() {
			line(th.Delete.Render(fmt.Sprintf("This repository's %s become the remote's. Type its name, %s, to confirm:", refCount(r.local), f.t.repo.Name)))
			line(label(4, "Name"))
			line("  " + f.name.View())
		}
		line(th.Note.Render("enter saves."))
	}
}

// refCount says n branches and tags.
func refCount(n int) string {
	if n == 1 {
		return "1 branch or tag"
	}
	return fmt.Sprintf("%d branches and tags", n)
}
