// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// byOrder answers each listing with one repository named after its order.
func byOrder(_ context.Context, opts metadata.ListOptions) ([]metadata.Repo, error) {
	name := map[metadata.OrderBy]string{
		metadata.OrderByUpdate:  "by-update",
		metadata.OrderByCreated: "by-created",
		metadata.OrderByName:    "by-name",
	}[opts.OrderBy]
	return []metadata.Repo{{Name: name, Path: name}}, nil
}

// TestStaleListingDropped changes the sort twice while the first listing is
// still loading: in whichever order the three replies arrive, only the newest
// may show.
func TestStaleListingDropped(t *testing.T) {
	for _, order := range drive.Orders(3) {
		m := New(byOrder)
		m = m.SetSize(100, 30)
		h := drive.Hold(m, m.Init())
		h.Press("o", "o")
		if h.Len() != 3 {
			t.Fatalf("%d listings loading, want 3", h.Len())
		}
		h.Deliver(order...)
		m = h.Settle()
		view := ansi.Strip(m.View())
		if !strings.Contains(view, "by-created") || strings.Contains(view, "by-update") || strings.Contains(view, "by-name") {
			t.Errorf("replies in order %v: an older listing replaced the newest:\n%s", order, view)
		}
		if m.loading {
			t.Errorf("replies in order %v: still loading after the newest reply", order)
		}
	}
}

// TestLoadingUntilNewest checks the screen keeps loading until the reply to
// its newest listing arrives.
func TestLoadingUntilNewest(t *testing.T) {
	m := New(byOrder)
	m = m.SetSize(100, 30)
	h := drive.Hold(m, m.Init())
	h.Press("r")
	if h.Deliver(0); !h.Model().loading {
		t.Error("an overtaken reply ended the loading")
	}
	if h.Settle().loading {
		t.Error("still loading after the newest reply")
	}
}

// TestNoOpenWhileLoading checks enter opens nothing while the list is
// loading again, its old items still under the cursor; once it is listed,
// it opens.
func TestNoOpenWhileLoading(t *testing.T) {
	m := New(byOrder)
	m = m.SetSize(100, 30)
	h := drive.Hold(m, m.Init())
	h.Settle()
	h.Press("r")
	held := h.Len()
	h.Press("enter")
	if h.Len() != held {
		t.Fatalf("enter while loading asked for %v", h.Settle())
	}
	h.Deliver(0)
	h.Press("enter")
	if h.Len() != 1 {
		t.Fatal("enter once listed opened nothing")
	}
}

// TestShrunkListingSelects checks a listing shorter than the one before,
// reloaded or filtered, leaves one selected: the last, if the one under the
// cursor is gone.
func TestShrunkListingSelects(t *testing.T) {
	n := 5
	load := func(_ context.Context, o metadata.ListOptions) ([]metadata.Repo, error) {
		var rs []metadata.Repo
		for i := range n {
			if name := fmt.Sprintf("r%d", i); strings.Contains(name, o.Query) {
				rs = append(rs, metadata.Repo{Name: name, Path: name})
			}
		}
		return rs, nil
	}
	for _, shrink := range [][]string{{"r"}, {":", "1", "enter"}} {
		n = 5
		m := New(load)
		m = m.SetSize(100, 30)
		m = drive.Run(m, m.Init())
		m = drive.Press(m, "down", "down", "down", "down") // on r4
		n = 2
		m = drive.Press(m, shrink...)
		_, cmd := m.Update(drive.Key("enter"))
		if cmd == nil {
			t.Errorf("%v: nothing selected once the listing shrank", shrink)
			continue
		}
		if sel, ok := cmd().(SelectedMsg); !ok || sel.Repo.Name != "r1" {
			t.Errorf("%v: enter opened %+v, want r1", shrink, sel)
		}
	}
}

// hintLines is the last non-blank lines of the view, from the first key hint.
func hintLines(m Model) string {
	view := strings.TrimRight(ansi.Strip(m.View()), " \n")
	i := strings.LastIndex(view, "↑/↓ move")
	if i < 0 {
		return ""
	}
	return view[strings.LastIndex(view[:i], "\n")+1:]
}

// TestFooterFitsAndExpands checks hints too long for the line are left out
// behind "? more", least useful first, and ? shows them all.
func TestFooterFitsAndExpands(t *testing.T) {
	m := New(byOrder)
	m = m.SetSize(100, 30)
	m, _ = m.Update(m.Init()())
	if f := hintLines(m); !strings.Contains(f, "r refresh") || strings.Contains(f, "?") {
		t.Errorf("wide footer = %q, want every hint and no ?", f)
	}

	m, _ = m.Update(tea.WindowSizeMsg{Width: 50, Height: 30})
	f := hintLines(m)
	if strings.Contains(f, "refresh") || !strings.Contains(f, ": search") || !strings.Contains(f, "esc/q back • ? more") {
		t.Errorf("narrow footer = %q, want refresh left out behind ? more", f)
	}
	listH := m.listHeight()

	m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"})
	f = hintLines(m)
	if !strings.Contains(f, "r refresh") || !strings.Contains(f, "? less") || strings.Count(f, "\n") == 0 {
		t.Errorf("expanded footer = %q, want every hint over several lines", f)
	}
	if m.listHeight() >= listH {
		t.Errorf("list height %d with help expanded, was %d", m.listHeight(), listH)
	}
	if m, _ = m.Update(tea.KeyPressMsg{Code: '?', Text: "?"}); !strings.Contains(hintLines(m), "? more") || m.listHeight() != listH {
		t.Error("second ? did not fold the help back")
	}
}

// TestTags checks the tags of the repositories listed are shown by their
// names, in parentheses, and only theirs.
func TestTags(t *testing.T) {
	two := func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
		return []metadata.Repo{{Name: "copy", Path: "a.git"}, {Name: "own", Path: "b.git"}}, nil
	}
	var asked []metadata.Repo
	tags := map[string][]string{"a.git": {"mirror"}}
	tagger := func(_ context.Context, repos []metadata.Repo) map[string][]string {
		asked = repos
		return tags
	}
	m := New(two).WithTags(tagger, nil)
	m = m.SetSize(100, 30)
	m = drive.Run(m, m.Init())
	view := ansi.Strip(m.View())
	if len(asked) != 2 || !strings.Contains(view, "copy (mirror)") || strings.Contains(view, "own (mirror)") {
		t.Errorf("asked of %v:\n%s", asked, view)
	}
}

// TestRetag checks the tags are asked for again once they changed, and the
// index waits for the next change as it does.
func TestRetag(t *testing.T) {
	two := func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
		return []metadata.Repo{{Name: "copy", Path: "a.git"}, {Name: "own", Path: "b.git"}}, nil
	}
	tags := map[string][]string{"a.git": {"mirror"}}
	waits := 0
	relabeled := func(msg tea.Msg) tea.Cmd { // the change has come, once run
		waits++
		return func() tea.Msg { return msg }
	}
	m := New(two).WithTags(func(context.Context, []metadata.Repo) map[string][]string { return tags }, relabeled)
	m = m.SetSize(100, 30)
	batch, _ := m.Init()().(tea.BatchMsg)
	if len(batch) != 2 || waits != 1 {
		t.Fatalf("Init: %d commands, %d waits", len(batch), waits)
	}
	m, _ = m.Update(batch[1]()) // the load
	tags = map[string][]string{"b.git": {"new"}}
	m, cmd := m.Update(batch[0]()) // the change
	batch, _ = cmd().(tea.BatchMsg)
	if len(batch) != 2 || waits != 2 {
		t.Fatalf("a change: %d commands, %d waits", len(batch), waits)
	}
	m = drive.Run(m, batch[1]) // the tags asked for again
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "own (new)") || strings.Contains(view, "copy (mirror)") {
		t.Errorf("retagged:\n%s", view)
	}
}

// TestRetagDuringLoad checks tags changed as a load ran, after it asked
// for them, are asked for again once it is done.
func TestRetagDuringLoad(t *testing.T) {
	two := func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
		return []metadata.Repo{{Name: "copy", Path: "a.git"}, {Name: "own", Path: "b.git"}}, nil
	}
	tags := map[string][]string{"a.git": {"mirror"}}
	relabeled := func(msg tea.Msg) tea.Cmd { return func() tea.Msg { return msg } }
	m := New(two).WithTags(func(context.Context, []metadata.Repo) map[string][]string { return tags }, relabeled)
	m = m.SetSize(100, 30)
	batch, _ := m.Init()().(tea.BatchMsg)
	loaded := batch[1]() // the load, its tags asked for
	tags = map[string][]string{"b.git": {"new"}}
	m, _ = m.Update(batch[0]()) // the change, as it runs
	m, cmd := m.Update(loaded)
	m = drive.Run(m, cmd)
	view := ansi.Strip(m.View())
	if !strings.Contains(view, "own (new)") || strings.Contains(view, "copy (mirror)") {
		t.Errorf("the tags as they changed during the load are not shown:\n%s", view)
	}
}

// TestLoadCancelled checks a load superseded by another, as the sort
// changes, is cancelled, and the one that superseded it is not; the
// session's end cancels them too.
func TestLoadCancelled(t *testing.T) {
	var ctxs []context.Context
	loader := func(ctx context.Context, opts metadata.ListOptions) ([]metadata.Repo, error) {
		ctxs = append(ctxs, ctx)
		return nil, ctx.Err()
	}
	session, end := context.WithCancel(t.Context())
	m := New(loader).WithContext(session)
	m = m.SetSize(100, 30)
	first := m.Init()
	m, second := m.Update(tea.KeyPressMsg{Code: 'o', Text: "o"})
	if second == nil {
		t.Fatal("o started no load")
	}
	drive.Replies(first)
	drive.Replies(second)
	if len(ctxs) != 2 || ctxs[0].Err() == nil || ctxs[1].Err() != nil {
		t.Fatalf("loads run in %v", ctxs)
	}
	end()
	if ctxs[1].Err() == nil {
		t.Error("the load runs on, the session ended")
	}
	_ = m
}

// TestLongNotes checks a notice, a query or an error however long, or of
// many lines, leaves the screen its height and width.
func TestLongNotes(t *testing.T) {
	long := strings.Repeat("very long words ", 30) + "\nand a second line"
	repos := func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
		return []metadata.Repo{{Name: "one", Path: "a.git"}}, nil
	}
	failing := func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
		return nil, errors.New(long)
	}
	for _, c := range []struct {
		name   string
		loader Loader
		set    func(Model) Model
	}{
		{"notice", repos, func(m Model) Model { return m.SetNotice(long) }},
		{"query", repos, func(m Model) Model { m.query = long; m.relayout(); return m }},
		{"error", failing, func(m Model) Model { return m }},
	} {
		for _, width := range []int{80, 120} {
			m := New(c.loader)
			m = m.SetSize(width, 24)
			m = drive.Run(m, m.Init())
			m = c.set(m)
			lines := strings.Split(m.View(), "\n")
			if len(lines) != 24 {
				t.Errorf("%s, width %d: %d lines, want 24:\n%s", c.name, width, len(lines), ansi.Strip(m.View()))
			}
			for _, l := range lines {
				if ansi.StringWidth(l) > width {
					t.Errorf("%s, width %d: a line of %d columns", c.name, width, ansi.StringWidth(l))
					break
				}
			}
		}
	}
}
