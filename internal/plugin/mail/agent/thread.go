// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"context"
	"fmt"
	"maps"
	"net/url"
	"slices"
	"strconv"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/cursor"
	tuijob "github.com/onee-only/sshtash/internal/frontend/utils/job"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/plugin/mail/internal/patch"
)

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

	diff *ext.DiffView
}

// series is a version of a series, and its diffs as they were sent.
type series struct {
	s   *api.Series
	err error
	// files are the files its patches change, each patch's diff of them,
	// and added and deleted the lines they add and delete; filesErr is
	// why they are not, if a diff could not be read.
	files          []ext.DiffFile
	added, deleted int
	filesErr       error
}

// went opens the thread Goto read, if it is the tab's kind, and says
// whether it was.
func (t *tab) went(msg gotoMsg) tea.Cmd {
	if msg.err != nil || msg.t.Kind != t.kind {
		return func() tea.Msg { return ext.GotoMsg{} }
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
	return tea.Batch(cmd, func() tea.Msg { return ext.GotoMsg{Found: true} })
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
		t.note = "sshtash-mail did not answer: " + widget.FirstLine(msg.err.Error())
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
				case ext.DiffAdd:
					out.added++
				case ext.DiffDelete:
					out.deleted++
				}
			}
		}
	}
	return out
}

func (t *tab) threadKey(msg tea.KeyPressMsg) tea.Cmd {
	o := t.open
	key := msg.String()
	if o.diff != nil {
		d, cmd := o.diff.Update(msg)
		if !d.IsOpen() {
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
	switch key {
	case "esc", "q":
		t.open.load.Stop()
		t.open = nil
		return t.load()
	case "up", "k", "down", "j", "pgup", "pgdown", "space", "ctrl+u", "ctrl+d", "g", "home", "G", "end":
		if key == "space" {
			key = "pgdown"
		}
		o.scroll, _ = cursor.Scroll(key, o.scroll, len(t.threadLines()), t.threadRoom())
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
	d, cmd := ext.NewDiffView(t.ctx, t.theme, fmt.Sprintf("#%d v%d as sent", o.num, v.N), s.files, t.fileSize)
	d = d.SetSize(t.width, t.height)
	o.diff = &d
	return cmd
}
