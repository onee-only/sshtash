// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mail

import (
	"context"
	"fmt"
	"maps"
	"net/http"
	"net/url"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	pluginapi "github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/patch"
	"github.com/onee-only/sshtash/plugin/remote"
	"github.com/onee-only/sshtash/plugin/text"
	"github.com/onee-only/sshtash/plugin/tui"
	tuijob "github.com/onee-only/sshtash/plugin/tui/job"
)

// The filters of a list.
const (
	showOpen = iota
	showClosed
	showAll
)

// tabs is the Issues and Patches tabs of a public repository: a private
// one is mailed nothing.
func (m *Mail) tabs(ctx context.Context, tc tui.TabContext) []tui.Tab {
	if tc.Repo.Private {
		return nil
	}
	var out []tui.Tab
	for _, kind := range []api.Kind{api.Issue, api.Patch} {
		t := &tab{m: m, ctx: ctx, repo: tc.Repo, admin: tc.Viewer.Admin, theme: tc.Theme, kind: kind}
		out = append(out, t.value())
	}
	return out
}

// tab is an Issues or Patches tab's state; Tab is it as a value.
type tab struct {
	m             *Mail
	ctx           context.Context
	repo          pluginapi.Repo
	admin         bool
	theme         tui.Theme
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

// thread is a thread opened.
type thread struct {
	num int
	// load is the thread read last, and ctx what it, and its next pages,
	// are read in.
	load    tuijob.Job
	ctx     context.Context
	loading bool
	err     error
	t       *api.Thread
	scroll  int
	confirm bool // x was pressed: y marks it spam
	// paging is whether the thread's next page of messages is being read.
	paging bool
	// whole is the whole text of messages cut short in t, read, by ID.
	whole map[string]string

	version int // index of the version shown, in t.Versions
	raw     bool
	// series are the versions' patches, by version.
	series map[int]*series

	diff *tui.DiffView
}

// series is a version of a series, and its diffs as they were sent.
type series struct {
	s   *api.Series
	err error
	// files are the files its patches change, each patch's diff of them,
	// and added and deleted the lines they add and delete; filesErr is
	// why they are not, if a diff could not be read.
	files          []tui.DiffFile
	added, deleted int
	filesErr       error
}

// Tab is the tab, a value.
type Tab struct{ t tab }

func (t *tab) value() Tab { return Tab{t: *t} }

type (
	// changedMsg: the repository's threads changed, or may have (see
	// tui.Signal).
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
		it  pluginapi.Item
		t   *api.Thread
		err error
	}
)

var _ tui.Linker = Tab{}

// Goto reads the thread it, to open it if it is of the tab's kind: its
// patches as sent, if it asks for its patches. An issue asked for so is
// opened as it is, saying it has none.
func (v Tab) Goto(it pluginapi.Item) (tui.Tab, tea.Cmd, bool) {
	t := v.t
	return v, func() tea.Msg {
		var th api.Thread
		err := t.ask(t.ctx, t.m.client, api.PathThread, url.Values{"num": {strconv.Itoa(it.Num)}}, &th)
		return gotoMsg{it: it, t: &th, err: err}
	}, true
}

// Link is the thread open: with its patches, if it is a patch's.
func (v Tab) Link() pluginapi.Item {
	if v.t.open == nil {
		return pluginapi.Item{}
	}
	return pluginapi.Item{Num: v.t.open.num, Patch: v.t.kind == api.Patch}
}

// went opens the thread Goto read, if it is the tab's kind, and says
// whether it was.
func (t *tab) went(msg gotoMsg) tea.Cmd {
	if msg.err != nil || msg.t.Kind != t.kind {
		return func() tea.Msg { return tui.GotoMsg{} }
	}
	num := msg.it.Num
	t.open = &thread{num: num, series: map[int]*series{}}
	t.open.load, t.open.ctx = tuijob.Start(t.ctx)
	cmd := t.threadLoaded(threadMsg{id: t.open.load.ID(), num: num, t: msg.t})
	if msg.it.Patch {
		if t.kind == api.Patch {
			t.open.raw = true
		} else {
			t.note = fmt.Sprintf("%s:%d is an issue, not a patch.", t.repo.Name, num)
		}
	}
	return tea.Batch(cmd, func() tea.Msg { return tui.GotoMsg{Found: true} })
}

// Init has the tab read, and wait for changes, as for a change.
func (v Tab) Init() tea.Cmd { return func() tea.Msg { return changedMsg{} } }

func (v Tab) Title() string {
	if v.t.kind == api.Patch {
		return "Patches"
	}
	return "Issues"
}

func (v Tab) SetSize(width, height int) tui.Tab {
	v.t.width, v.t.height = width, height
	if o := v.t.open; o != nil {
		c := *o // a copy, as in Update
		if c.diff != nil {
			d := c.diff.SetSize(width, height)
			c.diff = &d
		}
		v.t.open = &c
	}
	v.t.keepInView()
	return v
}

// Typing is spam to confirm: the tab has every key.
func (v Tab) Typing() bool      { return v.t.open != nil && v.t.open.confirm }
func (v Tab) Nested() bool      { return v.t.open != nil }
func (v Tab) View() string      { return v.t.view() }
func (v Tab) Hints() []tui.Hint { return v.t.hints() }

func (v Tab) Update(msg tea.Msg) (tui.Tab, tea.Cmd) {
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
	case tui.RenamedMsg:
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
			t.note = "sshtash-mail did not answer: " + text.FirstLine(msg.err.Error())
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
				t.note = "Could not read it whole: " + text.FirstLine(msg.err.Error())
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
	default:
		if o := t.open; o != nil && o.diff != nil {
			d, cmd := o.diff.Update(msg)
			o.diff = &d
			return cmd
		}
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
	page := max(t.height-3, 1)
	switch msg.String() {
	case "up", "k":
		t.cursor = max(t.cursor-1, 0)
	case "down", "j":
		t.cursor = min(t.cursor+1, max(len(items)-1, 0))
	case "pgup":
		t.cursor = max(t.cursor-page, 0)
	case "pgdown":
		t.cursor = min(t.cursor+page, max(len(items)-1, 0))
	case "g", "home":
		t.cursor = 0
	case "G", "end":
		t.cursor = max(len(items)-1, 0)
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
	}
	return t.readMore()
}

// loadThread reads the open thread; fresh, it is shown from its top, and
// otherwise as many of its messages are read again as were.
func (t *tab) loadThread(fresh bool) tea.Cmd {
	o := t.open
	o.load.Stop()
	o.load, o.ctx = tuijob.Start(t.ctx)
	o.loading, o.paging = fresh, false
	ctx, id, num, want := o.ctx, o.load.ID(), o.num, 0
	if !fresh && o.t != nil {
		want = len(o.t.Messages)
	}
	return func() tea.Msg {
		th, err := t.readThread(ctx, num, want)
		return threadMsg{id: id, num: num, t: th, err: err}
	}
}

// readThread reads the thread num, page by page until it has want
// messages or there are no more.
func (t *tab) readThread(ctx context.Context, num, want int) (*api.Thread, error) {
	var out *api.Thread
	after := ""
	for {
		page, err := t.readPage(ctx, num, after)
		if err != nil {
			return nil, err
		}
		if out == nil {
			out = page
		} else {
			out.Messages, out.More = append(out.Messages, page.Messages...), page.More
		}
		if !page.More || len(page.Messages) == 0 || len(out.Messages) >= want {
			return out, nil
		}
		after = page.Messages[len(page.Messages)-1].ID
	}
}

// readPage reads a page of the thread num: its messages after the one
// after, or from its first.
func (t *tab) readPage(ctx context.Context, num int, after string) (*api.Thread, error) {
	q := url.Values{"num": {strconv.Itoa(num)}}
	if after != "" {
		q.Set("after", after)
	}
	var th api.Thread
	if err := t.ask(ctx, t.m.client, api.PathThread, q, &th); err != nil {
		return nil, err
	}
	return &th, nil
}

// readMoreMessages reads the open thread's next page, if it has one.
func (t *tab) readMoreMessages() tea.Cmd {
	o := t.open
	if o.t == nil || !o.t.More || o.paging || len(o.t.Messages) == 0 {
		return nil
	}
	o.paging = true
	ctx, id, num, after := o.ctx, o.load.ID(), o.num, o.t.Messages[len(o.t.Messages)-1].ID
	return func() tea.Msg {
		page, err := t.readPage(ctx, num, after)
		return moreMsg{id: id, num: num, after: after, page: page, err: err}
	}
}

// moreLoaded adds the page read to the open thread, if it is still the
// one after its last message.
func (t *tab) moreLoaded(msg moreMsg) {
	o := t.open
	if o == nil || o.num != msg.num || !o.load.Is(msg.id) || o.t == nil {
		return
	}
	o.paging = false
	if msg.err != nil {
		t.note = "sshtash-mail did not answer: " + text.FirstLine(msg.err.Error())
		return
	}
	if n := len(o.t.Messages); n == 0 || o.t.Messages[n-1].ID != msg.after {
		return
	}
	th := *o.t // a copy: an older value of the tab keeps its own
	th.Messages, th.More = append(slices.Clip(th.Messages), msg.page.Messages...), msg.page.More
	o.t = &th
}

// readWhole reads the message id of the open thread whole.
func (t *tab) readWhole(id string) tea.Cmd {
	num := t.open.num
	return func() tea.Msg {
		var m api.Message
		err := t.ask(t.ctx, t.m.big, api.PathMessage, url.Values{"num": {strconv.Itoa(num)}, "id": {id}}, &m)
		return wholeMsg{num: num, id: id, text: m.Text, err: err}
	}
}

func (t *tab) threadLoaded(msg threadMsg) tea.Cmd {
	o := t.open
	if o == nil || o.num != msg.num || !o.load.Is(msg.id) {
		return nil
	}
	fresh := o.t == nil
	o.loading, o.err = false, msg.err
	if msg.err != nil {
		return nil
	}
	versions := 0
	if o.t != nil {
		versions = len(o.t.Versions)
	}
	o.t = msg.t
	var cmds []tea.Cmd
	if fresh || len(o.t.Versions) != versions {
		// The latest version, and its patches read again: they came.
		o.version = max(len(o.t.Versions)-1, 0)
		o.series = map[int]*series{}
		cmds = append(cmds, t.loadSeries())
	}
	if t.admin && o.t.Unread {
		cmds = append(cmds, t.post(api.PathRead, api.ReadRequest{Repo: t.repo.Path, Num: o.num}, ""))
	}
	return tea.Batch(cmds...)
}

// shownVersion is the version of the open thread shown, if it is a series.
func (o *thread) shownVersion() (api.Version, bool) {
	if o.t == nil || o.version >= len(o.t.Versions) {
		return api.Version{}, false
	}
	return o.t.Versions[o.version], true
}

// loadSeries reads the shown version's patches, if they are not read, and
// their diffs.
func (t *tab) loadSeries() tea.Cmd {
	o := t.open
	v, ok := o.shownVersion()
	if !ok || o.series[v.N] != nil {
		return nil
	}
	o.series = maps.Clone(o.series)
	o.series[v.N] = &series{}
	num := o.num
	return func() tea.Msg {
		var s api.Series
		err := t.ask(t.ctx, t.m.big, api.PathVersion, url.Values{"num": {strconv.Itoa(num)}, "version": {strconv.Itoa(v.N)}}, &s)
		if err != nil {
			return seriesMsg{num: num, n: v.N, s: &series{err: err}}
		}
		return seriesMsg{num: num, n: v.N, s: readSeries(&s)}
	}
}

// readSeries is s, its diffs read.
func readSeries(s *api.Series) *series {
	out := &series{s: s}
	patches := make([]patch.Patch, 0, len(s.Patches))
	for _, p := range s.Patches {
		patches = append(patches, patch.Patch{Index: p.Index, Title: p.Title, Diff: p.Diff})
	}
	out.files, out.filesErr = patch.Files(patches)
	for _, f := range out.files {
		for _, h := range f.Hunks {
			for _, l := range h.Lines {
				switch l.Op {
				case tui.DiffAdd:
					out.added++
				case tui.DiffDelete:
					out.deleted++
				}
			}
		}
	}
	return out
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

func (t *tab) threadKey(msg tea.KeyPressMsg) tea.Cmd {
	o := t.open
	key := msg.String()
	if o.diff != nil {
		d, cmd := o.diff.Update(msg)
		if !d.Open() {
			o.diff = nil
			return nil
		}
		o.diff = &d
		return cmd
	}
	if o.confirm {
		o.confirm = false
		if key == "y" {
			return t.post(api.PathHide, api.HideRequest{Repo: t.repo.Path, Num: o.num, Hidden: api.Spam}, "Marked spam: what its sender mails is hidden.")
		}
		t.note = "Kept."
		return nil
	}
	t.note = ""
	page := max(t.height-2, 1)
	switch key {
	case "esc", "q":
		t.open.load.Stop()
		t.open = nil
		return t.load()
	case "up", "k":
		o.scroll = max(o.scroll-1, 0)
	case "down", "j":
		o.scroll++
	case "pgup":
		o.scroll = max(o.scroll-page, 0)
	case "pgdown", "space":
		o.scroll += page
	case "g", "home":
		o.scroll = 0
	case "G", "end":
		o.scroll = 1 << 30
	case "r":
		return t.loadThread(false)
	case "m":
		return t.readMoreMessages()
	case "f":
		if id := t.truncatedShown(); id != "" {
			return t.readWhole(id)
		}
	case "[", "]":
		if o.t == nil || len(o.t.Versions) < 2 {
			return nil
		}
		step := map[string]int{"[": -1, "]": 1}[key]
		o.version = min(max(o.version+step, 0), len(o.t.Versions)-1)
		return t.loadSeries()
	case "p":
		if t.kind == api.Patch {
			o.raw = !o.raw
			o.scroll = 0
		}
	case "d":
		return t.openDiff()
	case "s":
		if t.admin && o.t != nil {
			state, note := api.Closed, "Closed."
			if o.t.State == api.Closed {
				state, note = api.Open, "Reopened."
			}
			return t.post(api.PathState, api.StateRequest{Repo: t.repo.Path, Num: o.num, State: state}, note)
		}
	case "u":
		if t.admin && o.t != nil {
			hidden, note := api.Unwanted, "Hidden."
			if o.t.Hidden != "" {
				hidden, note = "", "Shown again."
			}
			return t.post(api.PathHide, api.HideRequest{Repo: t.repo.Path, Num: o.num, Hidden: hidden}, note)
		}
	case "x":
		if t.admin && o.t != nil && o.t.Hidden == "" {
			o.confirm = true
		}
	}
	return nil
}

// shownSeries is the shown version's series, nil if there is none yet.
func (t *tab) shownSeries() *series {
	v, ok := t.open.shownVersion()
	if !ok {
		return nil
	}
	return t.open.series[v.N]
}

// openDiff shows the shown version's diffs, as they were sent.
func (t *tab) openDiff() tea.Cmd {
	o := t.open
	s := t.shownSeries()
	switch {
	case s == nil || s.s == nil:
		return nil
	case s.filesErr != nil:
		t.note = "Its diffs could not be read: p shows the patches as sent."
		return nil
	case len(s.files) == 0:
		t.note = "Its patches change no file."
		return nil
	}
	v, _ := o.shownVersion()
	d, cmd := tui.NewDiffView(t.ctx, t.theme, fmt.Sprintf("#%d v%d as sent", o.num, v.N), s.files)
	d = d.SetSize(t.width, t.height)
	o.diff = &d
	return cmd
}

func short(hash string) string { return hash[:min(len(hash), 7)] }

func (t *tab) hints() []tui.Hint {
	o := t.open
	switch {
	case o == nil:
		h := []tui.Hint{tui.Bind("↑/↓", "move"), tui.Bind("enter", "open"), tui.Bind("o", "open/closed/all")}
		if t.admin {
			desc := "show hidden"
			if t.showHidden {
				desc = "hide hidden"
			}
			h = append(h, tui.Bind("h", desc))
		}
		return h
	case o.diff != nil:
		return o.diff.Hints()
	case o.confirm:
		return []tui.Hint{tui.Bind("y", "mark spam"), tui.Bind("any", "keep")}
	}
	h := []tui.Hint{tui.Bind("↑/↓", "scroll")}
	if o.t != nil && o.t.More && !o.raw {
		h = append(h, tui.Bind("m", "more messages"))
	}
	if t.truncatedShown() != "" {
		h = append(h, tui.Bind("f", "whole message"))
	}
	if t.kind == api.Patch {
		h = append(h, tui.Bind("d", "diff"))
		raw := "patches"
		if o.raw {
			raw = "thread"
		}
		h = append(h, tui.Bind("p", raw))
		if o.t != nil && len(o.t.Versions) > 1 {
			h = append(h, tui.Bind("[/]", "version"))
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
		h = append(h, tui.Bind("s", state), tui.Bind("u", hide))
		if o.t.Hidden == "" {
			h = append(h, tui.Bind("x", "spam"))
		}
	}
	return append(h, tui.Bind("esc/q", "list"))
}
