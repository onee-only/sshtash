// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"context"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/cursor"
	tuijob "github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/plugin/utils/remote"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
)

// The filters of a list.
const (
	showOpen = iota
	showClosed
	showAll
)

// tabs is the Issues and Patches tabs of a public repository: a private
// one is mailed nothing.
func (m *Mail) tabs(ctx context.Context, tc ext.TabContext) []ext.Tab {
	if tc.Repo.Private {
		return nil
	}
	var out []ext.Tab
	for _, kind := range []api.Kind{api.Issue, api.Patch} {
		t := &tab{
			m:     m,
			ctx:   ctx,
			repo:  tc.Repo,
			admin: tc.Viewer.Admin,
			theme: tc.Theme,
			kind:  kind,
		}
		out = append(out, t.value())
	}
	return out
}

// tab is an Issues or Patches tab's state; Tab is it as a value.
type tab struct {
	m             *Mail
	ctx           context.Context
	repo          metadata.Repo
	admin         bool
	theme         ext.Theme
	kind          api.Kind
	width, height int

	// list is the list asked for last, and listCtx what it, and its
	// next pages, are read in.
	list    tuijob.Job
	listCtx context.Context
	note    string

	listed  bool
	listErr error
	items   []api.Summary
	// more is whether there are threads after items, read as the cursor
	// nears them; paging, whether they are being read.
	more, paging bool
	cursor       int
	scroll       int
	filter       int
	showHidden   bool

	open *thread
}

// Tab is the tab, a value.
type Tab struct{ t tab }

func (t *tab) value() Tab { return Tab{t: *t} }

type (
	// changedMsg: the repository's threads changed, or may have (see
	// ext.Signal).
	changedMsg struct{}
	// listedMsg is the list read from its top, or, numbered below
	// before, its next page.
	listedMsg struct {
		id     uint64
		before int
		page   api.Threads
		err    error
	}
	threadMsg struct {
		id  uint64
		num int
		t   *api.Thread
		err error
	}
	// moreMsg is the open thread's next page, of the messages after the
	// one after.
	moreMsg struct {
		id    uint64
		num   int
		after string
		page  *api.Thread
		err   error
	}
	// wholeMsg is a message of the open thread, its text whole.
	wholeMsg struct {
		num  int
		id   string
		text string
		err  error
	}
	seriesMsg struct {
		num, n int
		s      *series
	}
	actedMsg struct {
		num  int
		note string
		err  error
	}
	// gotoMsg is the thread an address names, read for Goto.
	gotoMsg struct {
		it  address.Item
		t   *api.Thread
		err error
	}
)

var (
	_ ext.Linker = Tab{}
	_ ext.Hider  = Tab{}
)

// Hidden is whether the tab is not shown: the repository does not take
// its kind by mail, and the viewer is not the admin, or it has no thread of
// it open.
func (v Tab) Hidden() bool {
	t := v.t
	t.m.mu.Lock()
	a, c := t.m.accepts[t.repo.Path].OrNone(), t.m.counts[t.repo.Path]
	t.m.mu.Unlock()
	open := c.Issues
	if t.kind == api.Patch {
		open = c.Patches
		if a == api.AcceptsAll {
			return false
		}
	} else if a != api.AcceptsNone {
		return false
	}
	return !t.admin || open == 0
}

// Goto reads the thread it, to open it if it is of the tab's kind: its
// patches as sent, if it asks for its patches. An issue asked for so is
// opened as it is, saying it has none.
func (v Tab) Goto(it address.Item) (ext.Tab, tea.Cmd, bool) {
	t := v.t
	return v, func() tea.Msg {
		var th api.Thread
		err := t.ask(t.ctx, t.m.client, api.PathThread, url.Values{"num": {strconv.Itoa(it.Num)}}, &th)
		return gotoMsg{it: it, t: &th, err: err}
	}, true
}

// Link is the thread open: with its patches, if it is a patch's.
func (v Tab) Link() address.Item {
	if v.t.open == nil {
		return address.Item{}
	}
	return address.Item{Num: v.t.open.num, Patch: v.t.kind == api.Patch}
}

// Init has the tab read, and wait for changes, as for a change.
func (v Tab) Init() tea.Cmd { return func() tea.Msg { return changedMsg{} } }

func (v Tab) Title() string {
	if v.t.kind == api.Patch {
		return "Patches"
	}
	return "Issues"
}

func (v Tab) SetSize(width, height int) ext.Tab {
	v.t.width, v.t.height = width, height
	if o := v.t.open; o != nil {
		c := *o // a copy, as in Update
		v.t.open = &c
	}
	v.t.keepInView()
	return v
}

// Typing is spam to confirm: the tab has every key.
func (v Tab) Typing() bool             { return v.t.open != nil && v.t.open.confirm }
func (v Tab) Nested() bool             { return v.t.open != nil }
func (v Tab) View() string             { return v.t.view() }
func (v Tab) Hints() []keyhint.Binding { return v.t.hints() }

func (v Tab) Update(msg tea.Msg) (ext.Tab, tea.Cmd) {
	t := v.t
	if t.open != nil {
		// A copy, of this tab: the old value keeps its own.
		o := *t.open
		t.open = &o
	}
	cmd := t.update(msg)
	t.keepInView()
	return t.value(), cmd
}

func (t *tab) update(msg tea.Msg) tea.Cmd {
	switch msg := msg.(type) {
	case ext.RenamedMsg:
		// The repository was saved, renamed perhaps: its Path is the same,
		// so what was asked for still holds, but its address, from its
		// name, may have changed.
		t.repo = msg.Repo
	case changedMsg:
		// Waiting first, then reading: no change is missed.
		cmds := []tea.Cmd{t.m.signal(t.repo.Path, t.kind).Wait(t.ctx, changedMsg{}), t.load()}
		if t.open != nil {
			cmds = append(cmds, t.loadThread(false))
		}
		return tea.Batch(cmds...)
	case listedMsg:
		if !t.list.Is(msg.id) {
			break
		}
		switch {
		case msg.before == 0:
			t.listed, t.listErr = true, msg.err
			t.items, t.more = msg.page.Items, msg.page.More
		case msg.err != nil:
			// Read again as the cursor moves.
			t.paging = false
			t.note = "sshtash-mail did not answer: " + widget.FirstLine(msg.err.Error())
		default:
			t.paging = false
			t.items, t.more = append(slices.Clip(t.items), msg.page.Items...), msg.page.More
		}
		t.cursor = max(min(t.cursor, len(t.items)-1), 0)
		return t.readMore()
	case threadMsg:
		return t.threadLoaded(msg)
	case moreMsg:
		t.moreLoaded(msg)
	case wholeMsg:
		if o := t.open; o != nil && o.num == msg.num {
			if msg.err != nil {
				t.note = "Could not read it whole: " + widget.FirstLine(msg.err.Error())
				break
			}
			o.whole = maps.Clone(o.whole)
			if o.whole == nil {
				o.whole = map[string]string{}
			}
			o.whole[msg.id] = msg.text
		}
	case gotoMsg:
		return t.went(msg)
	case seriesMsg:
		if o := t.open; o != nil && o.num == msg.num {
			o.series = maps.Clone(o.series)
			o.series[msg.n] = msg.s
		}
	case actedMsg:
		t.note = msg.note
		if msg.err != nil {
			t.note = "Could not: " + msg.err.Error()
		}
		cmds := []tea.Cmd{t.load()}
		if t.open != nil && t.open.num == msg.num {
			cmds = append(cmds, t.loadThread(false))
		}
		return tea.Batch(cmds...)
	case tea.KeyPressMsg:
		if t.open != nil {
			return t.threadKey(msg)
		}
		return t.listKey(msg)
	}
	return nil
}

// ask asks the daemon, through c, of the tab's repository and as its
// viewer, out decoded from its answer.
func (t *tab) ask(ctx context.Context, c *remote.Client, path string, q url.Values, out any) error {
	q.Set("repo", t.repo.Path)
	if t.admin {
		q.Set("admin", "1")
	}
	return c.JSON(ctx, http.MethodGet, path+"?"+q.Encode(), nil, out)
}

// pageSize is how many threads the list reads at once: a variable, for
// the tests.
var pageSize = 100

// load reads the list again from its top: as many pages as it has read,
// to keep its place.
func (t *tab) load() tea.Cmd {
	t.list.Stop()
	t.list, t.listCtx = tuijob.Start(t.ctx)
	t.paging = false
	return t.read(0, max((len(t.items)+pageSize-1)/pageSize, 1)*pageSize)
}

// reload reads the list afresh, as its filter changed: from its first
// page, shown loading.
func (t *tab) reload() tea.Cmd {
	t.listed, t.listErr, t.items, t.more, t.cursor = false, nil, nil, false, 0
	return t.load()
}

// readMore reads the list's next page, if there is one and the cursor is
// within a screen of its end.
func (t *tab) readMore() tea.Cmd {
	if !t.more || t.paging || t.cursor+t.listRoom() < len(t.items) {
		return nil
	}
	t.paging = true
	return t.read(t.items[len(t.items)-1].Num, pageSize)
}

// read reads at most limit threads the filter shows, numbered below
// before if it is not 0.
func (t *tab) read(before, limit int) tea.Cmd {
	q := url.Values{"kind": {string(t.kind)}, "limit": {strconv.Itoa(limit)}}
	switch t.filter {
	case showOpen:
		q.Set("state", string(api.Open))
	case showClosed:
		q.Set("state", string(api.Closed))
	}
	if t.showHidden {
		q.Set("hidden", "1")
	}
	if before > 0 {
		q.Set("before", strconv.Itoa(before))
	}
	ctx, id := t.listCtx, t.list.ID()
	return func() tea.Msg {
		var page api.Threads
		err := t.ask(ctx, t.m.client, api.PathThreads, q, &page)
		return listedMsg{id: id, before: before, page: page, err: err}
	}
}

func (t *tab) listKey(msg tea.KeyPressMsg) tea.Cmd {
	t.note = ""
	items := t.items
	switch msg.String() {
	case "o":
		t.filter = (t.filter + 1) % 3
		return t.reload()
	case "h":
		if t.admin {
			t.showHidden = !t.showHidden
			return t.reload()
		}
	case "r":
		return t.load()
	case "enter", "right", "l":
		if t.cursor < len(items) {
			t.open = &thread{num: items[t.cursor].Num, series: map[int]*series{}}
			return t.loadThread(true)
		}
	default:
		t.cursor, _ = cursor.Move(msg.String(), t.cursor, len(items), t.listRoom())
	}
	return t.readMore()
}

// post asks the daemon, as the admin, to change a thread; note says it
// did.
func (t *tab) post(path string, req any, note string) tea.Cmd {
	num := 0
	if t.open != nil {
		num = t.open.num
	}
	return func() tea.Msg {
		err := t.m.client.JSON(t.ctx, http.MethodPost, path, req, nil)
		return actedMsg{num: num, note: note, err: err}
	}
}

func short(hash string) string { return hash[:min(len(hash), 7)] }

func (t *tab) hints() []keyhint.Binding {
	o := t.open
	switch {
	case o == nil:
		h := []keyhint.Binding{keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "open"), keyhint.Bind("o", "open/closed/all")}
		if t.admin {
			desc := "show hidden"
			if t.showHidden {
				desc = "hide hidden"
			}
			h = append(h, keyhint.Bind("h", desc))
		}
		return h
	case o.confirm:
		return []keyhint.Binding{keyhint.Bind("y", "mark spam"), keyhint.Bind("any", "keep")}
	}
	h := []keyhint.Binding{keyhint.Bind("↑/↓", "scroll")}
	if o.t != nil && o.t.More && !o.raw {
		h = append(h, keyhint.Bind("m", "more messages"))
	}
	if t.truncatedShown() != "" {
		h = append(h, keyhint.Bind("f", "whole message"))
	}
	if t.kind == api.Patch {
		h = append(h, keyhint.Bind("d", "diff"))
		raw := "patches"
		if o.raw {
			raw = "thread"
		}
		h = append(h, keyhint.Bind("p", raw))
		if o.t != nil && len(o.t.Versions) > 1 {
			h = append(h, keyhint.Bind("[/]", "version"))
		}
	}
	if t.admin && o.t != nil {
		state := "close"
		if o.t.State == api.Closed {
			state = "reopen"
		}
		hide := "hide"
		if o.t.Hidden != "" {
			hide = "show"
		}
		h = append(h, keyhint.Bind("s", state), keyhint.Bind("u", hide))
		if o.t.Hidden == "" {
			h = append(h, keyhint.Bind("x", "spam"))
		}
	}
	return append(h, keyhint.Bind("esc/q", "list"))
}
