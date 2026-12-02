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

	seq  int // of the list asked for last
	note string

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
	num     int
	seq     int
	loading bool
	err     error
	t       *api.Thread
	scroll  int
	confirm bool // x was pressed: y marks it spam

	version int // index of the version shown, in t.Versions
	raw     bool
	// series are the versions' patches, applied, by version.
	series map[int]*series
	// chosen is the branch chosen to apply to, "" for the series' own.
	chosen   string
	picking  bool
	branches []pluginapi.Ref
	pick     int

	diff *tui.DiffView
}

// series is a version of a series, and what it does to its target.
type series struct {
	s       *api.Series
	err     error
	applied *applied
}

// applied is a series applied to a target.
type applied struct {
	branch string // the target asked for, "" for the series' own
	target target
	result patch.Result
	// added and deleted are the lines the result's files add and delete.
	added, deleted int
	err            error
	working        bool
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
		seq, before int
		page        api.Threads
		err         error
	}
	threadMsg struct {
		seq, num int
		t        *api.Thread
		err      error
	}
	seriesMsg struct {
		num, n int
		s      *api.Series
		err    error
	}
	appliedMsg struct {
		num, n   int
		branch   string
		target   target
		branches []pluginapi.Ref
		result   patch.Result
		added    int
		deleted  int
		err      error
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
		err := t.ask(t.m.client, api.PathThread, url.Values{"num": {strconv.Itoa(it.Num)}}, &th)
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
	t.open.seq++
	cmd := t.threadLoaded(threadMsg{seq: t.open.seq, num: num, t: msg.t})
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
		if msg.seq != t.seq {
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
	case gotoMsg:
		return t.went(msg)
	case seriesMsg:
		if o := t.open; o != nil && o.num == msg.num {
			o.series = maps.Clone(o.series)
			o.series[msg.n] = &series{s: msg.s, err: msg.err}
			if msg.err == nil {
				return t.apply()
			}
		}
	case appliedMsg:
		if o := t.open; o != nil && o.num == msg.num {
			if s := o.series[msg.n]; s != nil && s.applied != nil && s.applied.branch == msg.branch {
				o.series = maps.Clone(o.series)
				o.series[msg.n] = &series{s: s.s, applied: &applied{
					branch: msg.branch, target: msg.target, result: msg.result, added: msg.added, deleted: msg.deleted, err: msg.err,
				}}
				o.branches = msg.branches
			}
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
func (t *tab) ask(c *remote.Client, path string, q url.Values, out any) error {
	q.Set("repo", t.repo.Path)
	if t.admin {
		q.Set("admin", "1")
	}
	return c.JSON(t.ctx, http.MethodGet, path+"?"+q.Encode(), nil, out)
}

// pageSize is how many threads the list reads at once: a variable, for
// the tests.
var pageSize = 100

// load reads the list again from its top: as many pages as it has read,
// to keep its place.
func (t *tab) load() tea.Cmd {
	t.seq++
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
	seq := t.seq
	return func() tea.Msg {
		var page api.Threads
		err := t.ask(t.m.client, api.PathThreads, q, &page)
		return listedMsg{seq: seq, before: before, page: page, err: err}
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

// loadThread reads the open thread; fresh, it is shown from its top.
func (t *tab) loadThread(fresh bool) tea.Cmd {
	o := t.open
	o.seq++
	o.loading = fresh
	seq, num := o.seq, o.num
	return func() tea.Msg {
		var th api.Thread
		err := t.ask(t.m.client, api.PathThread, url.Values{"num": {strconv.Itoa(num)}}, &th)
		if err != nil {
			return threadMsg{seq: seq, num: num, err: err}
		}
		return threadMsg{seq: seq, num: num, t: &th}
	}
}

func (t *tab) threadLoaded(msg threadMsg) tea.Cmd {
	o := t.open
	if o == nil || o.num != msg.num || o.seq != msg.seq {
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

// loadSeries reads the shown version's patches, if they are not read.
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
		err := t.ask(t.m.big, api.PathVersion, url.Values{"num": {strconv.Itoa(num)}, "version": {strconv.Itoa(v.N)}}, &s)
		if err != nil {
			return seriesMsg{num: num, n: v.N, err: err}
		}
		return seriesMsg{num: num, n: v.N, s: &s}
	}
}

// apply applies the shown version to its target, in the background.
func (t *tab) apply() tea.Cmd {
	o := t.open
	v, ok := o.shownVersion()
	s := o.series[v.N]
	if !ok || s == nil || s.s == nil {
		return nil
	}
	if a := s.applied; a != nil && a.branch == o.chosen {
		return nil
	}
	o.series = maps.Clone(o.series)
	o.series[v.N] = &series{s: s.s, applied: &applied{branch: o.chosen, working: true}}
	num, chosen, sr := o.num, o.chosen, s.s
	return func() tea.Msg {
		msg := appliedMsg{num: num, n: v.N, branch: chosen}
		r, err := t.m.host.Open(t.ctx, t.repo.Path)
		if err != nil {
			msg.err = err
			return msg
		}
		behind := func(b pluginapi.Ref) int { return t.m.behinds.of(t.ctx, t.repo.Path, r, b, v.Base) }
		tg, branches, err := chooseTarget(t.ctx, r, v, behind)
		msg.branches = branches
		if err != nil {
			msg.err = err
			return msg
		}
		if chosen != "" {
			i := slices.IndexFunc(branches, func(b pluginapi.Ref) bool { return b.Full == chosen })
			if i < 0 {
				msg.err = fmt.Errorf("%s is not a branch now", chosen)
				return msg
			}
			tg = target{Branch: branches[i], Why: "chosen", Behind: behind(branches[i])}
		}
		msg.target = tg
		var patches []patch.Patch
		for _, p := range sr.Patches {
			patches = append(patches, patch.Patch{Index: p.Index, Title: p.Title, Diff: p.Diff})
		}
		msg.result = patch.Apply(t.ctx, newTreeSource(r, tg.Branch.Hash), patches)
		for _, f := range msg.result.Files {
			a, d := tui.DiffCount(f.Old, f.New, maxFile)
			msg.added, msg.deleted = msg.added+a, msg.deleted+d
		}
		return msg
	}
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
	if o.picking {
		return t.pickKey(key)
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
	case "[", "]":
		if o.t == nil || len(o.t.Versions) < 2 {
			return nil
		}
		step := map[string]int{"[": -1, "]": 1}[key]
		o.version = min(max(o.version+step, 0), len(o.t.Versions)-1)
		if cmd := t.loadSeries(); cmd != nil {
			return cmd
		}
		return t.apply()
	case "p":
		if t.kind == api.Patch {
			o.raw = !o.raw
			o.scroll = 0
		}
	case "t":
		if t.kind == api.Patch && len(o.branches) > 0 {
			o.picking, o.pick = true, 0
			if s := t.shownSeries(); s != nil && s.applied != nil {
				o.pick = max(slices.IndexFunc(o.branches, func(b pluginapi.Ref) bool { return b.Full == s.applied.target.Branch.Full }), 0)
			}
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

func (t *tab) pickKey(key string) tea.Cmd {
	o := t.open
	switch key {
	case "esc", "q":
		o.picking = false
	case "up", "k":
		o.pick = max(o.pick-1, 0)
	case "down", "j":
		o.pick = min(o.pick+1, len(o.branches)-1)
	case "enter":
		o.picking = false
		o.chosen = o.branches[o.pick].Full
		return t.apply()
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

// openDiff shows what the shown version does to its target.
func (t *tab) openDiff() tea.Cmd {
	o := t.open
	s := t.shownSeries()
	if s == nil || s.applied == nil || s.applied.working || s.applied.err != nil {
		return nil
	}
	a := s.applied
	if a.result.Failure != nil {
		t.note = "It does not apply to " + a.target.Branch.Name + ": p shows the patches as sent."
		return nil
	}
	files := make([]tui.DiffFile, 0, len(a.result.Files))
	for _, f := range a.result.Files {
		status := map[patch.Status]tui.ChangeStatus{
			patch.Modified: tui.ChangeModified, patch.Added: tui.ChangeAdded,
			patch.Deleted: tui.ChangeDeleted, patch.Renamed: tui.ChangeRenamed,
		}[f.Status]
		files = append(files, tui.DiffFile{Path: f.Path, From: f.From, Status: status, Old: f.Old, New: f.New})
	}
	v, _ := o.shownVersion()
	title := fmt.Sprintf("#%d v%d on %s %s", o.num, v.N, a.target.Branch.Name, short(a.target.Branch.Hash))
	d, cmd := tui.NewDiffView(t.ctx, t.theme, title, files)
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
	case o.picking:
		return []tui.Hint{tui.Bind("↑/↓", "move"), tui.Bind("enter", "apply to it"), tui.Bind("esc", "cancel")}
	case o.confirm:
		return []tui.Hint{tui.Bind("y", "mark spam"), tui.Bind("any", "keep")}
	}
	h := []tui.Hint{tui.Bind("↑/↓", "scroll")}
	if t.kind == api.Patch {
		h = append(h, tui.Bind("d", "diff"), tui.Bind("t", "target"))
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
