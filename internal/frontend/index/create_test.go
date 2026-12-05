// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"context"
	"slices"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// catalog is a listing to create repositories in: each creation is
// recorded and listed from then on, unless refused.
type catalog struct {
	repos   []metadata.Repo
	created []metadata.Repo
	refuse  error
}

func (c *catalog) list(context.Context, metadata.ListOptions) ([]metadata.Repo, error) {
	return slices.Clone(c.repos), nil
}

func (c *catalog) create(ch repos.Change) (metadata.Repo, error) {
	if c.refuse != nil {
		return metadata.Repo{}, c.refuse
	}
	r := metadata.Repo{Name: ch.Name, Path: "id.git", Description: ch.Description, Private: ch.Private}
	c.repos = append(c.repos, r)
	c.created = append(c.created, r)
	return r, nil
}

// screen stands in for the root model: it keeps the repositories the index
// opens.
type screen struct {
	m      Model
	opened []metadata.Repo
}

func (s screen) Update(msg tea.Msg) (screen, tea.Cmd) {
	if msg, ok := msg.(SelectedMsg); ok {
		s.opened = append(s.opened, msg.Repo)
		return s, nil
	}
	var cmd tea.Cmd
	s.m, cmd = s.m.Update(msg)
	return s, cmd
}

// newScreen is a 100×30 index over c, loaded, able to create in it.
func newScreen(c *catalog) screen {
	m := New(c.list).WithCreator(c.create)
	m.SetSize(100, 30)
	return drive.Run(screen{m: m}, m.Init())
}

func typeText(s screen, text string) screen {
	for _, c := range text {
		s = drive.Send(s, tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	return s
}

func plain(s screen) string { return ansi.Strip(s.m.View()) }

// TestCreate checks that n shows the form, which takes every key, and that
// creating lists the new repository and opens it.
func TestCreate(t *testing.T) {
	c := &catalog{repos: []metadata.Repo{{Name: "old"}}}
	s := drive.Press(newScreen(c), "n")
	if !s.m.Typing() || !strings.Contains(plain(s), "New repository") || strings.Contains(plain(s), "old") {
		t.Fatalf("n: typing %v, view:\n%s", s.m.Typing(), plain(s))
	}
	if !strings.Contains(lastLine(s), "enter create") {
		t.Errorf("hints = %q, want the form's", lastLine(s))
	}
	s = typeText(s, "team-q")
	s = drive.Press(s, "tab")
	s = typeText(s, "o r q ?")
	s = drive.Press(s, "tab", "space", "enter")

	if len(c.created) != 1 || c.created[0].Name != "team-q" || c.created[0].Description != "o r q ?" || !c.created[0].Private {
		t.Fatalf("created %+v", c.created)
	}
	if len(s.opened) != 1 || s.opened[0].Name != "team-q" {
		t.Errorf("opened %+v, want the new repository", s.opened)
	}
	if s.m.Typing() || !strings.Contains(plain(s), "team-q") || !strings.Contains(plain(s), "old") {
		t.Errorf("after creating: typing %v, view:\n%s\nwant both repositories listed", s.m.Typing(), plain(s))
	}
}

// TestCreateRefused checks a refused creation stays in the form, saying
// why, and that esc leaves it with nothing created.
func TestCreateRefused(t *testing.T) {
	c := &catalog{refuse: metadata.ErrExists}
	s := drive.Press(typeText(drive.Press(newScreen(c), "n"), "taken"), "enter")
	if !s.m.Typing() || !strings.Contains(plain(s), "Repository already exists.") || len(s.opened) != 0 {
		t.Fatalf("refused: typing %v, opened %+v, view:\n%s", s.m.Typing(), s.opened, plain(s))
	}
	if s = drive.Press(s, "esc"); s.m.Typing() || strings.Contains(plain(s), "New repository") {
		t.Errorf("esc: typing %v, view:\n%s", s.m.Typing(), plain(s))
	}
	// esc left the form, not the screen: the list's keys work again.
	if s = drive.Press(s, "n"); !s.m.Typing() || strings.Contains(plain(s), "exists") {
		t.Errorf("n again: typing %v, view:\n%s\nwant a fresh form", s.m.Typing(), plain(s))
	}
}

// TestCreateUnavailable checks that without a Creator n does nothing and
// is not offered.
func TestCreateUnavailable(t *testing.T) {
	c := &catalog{}
	m := New(c.list)
	m.SetSize(100, 30)
	s := drive.Press(drive.Run(screen{m: m}, m.Init()), "?", "n")
	if s.m.Typing() || strings.Contains(plain(s), "New repository") || strings.Contains(plain(s), "n new") {
		t.Errorf("typing %v, view:\n%s", s.m.Typing(), plain(s))
	}
	if s = drive.Press(newScreen(c), "?"); !strings.Contains(plain(s), "n new") {
		t.Errorf("with a Creator n is not offered:\n%s", plain(s))
	}
}

// TestCreateFillsScreen checks the screen keeps its height with the form,
// its error, and a notice.
func TestCreateFillsScreen(t *testing.T) {
	c := &catalog{refuse: metadata.ErrExists}
	check := func(state string, s screen) {
		t.Helper()
		if n := len(strings.Split(s.m.View(), "\n")); n != 30 {
			t.Errorf("%s: %d lines, want 30", state, n)
		}
	}
	s := drive.Press(newScreen(c), "n")
	check("form", s)
	check("refused", drive.Press(s, "enter"))
	many := &catalog{}
	for i := range 40 {
		many.repos = append(many.repos, metadata.Repo{Name: strings.Repeat("r", i+1)})
	}
	// Rows are several lines tall: at some heights two more lines fit no
	// more rows.
	for h := 24; h < 30; h++ {
		s = newScreen(many)
		s.m.SetSize(100, h)
		s.m = s.m.SetNotice("Deleted x.")
		if n := len(strings.Split(s.m.View(), "\n")); n != h {
			t.Errorf("a full list and a notice at height %d: %d lines", h, n)
		}
	}
}

// TestNotice checks a notice shows until the next key.
func TestNotice(t *testing.T) {
	s := newScreen(&catalog{})
	s.m = s.m.SetNotice("Deleted team-q.")
	if !strings.Contains(plain(s), "Deleted team-q.") {
		t.Fatalf("no notice:\n%s", plain(s))
	}
	if s = drive.Press(s, "j"); strings.Contains(plain(s), "Deleted") {
		t.Errorf("the notice outlived a key:\n%s", plain(s))
	}
}

// lastLine is the last line of the screen: its hints.
func lastLine(s screen) string {
	view := strings.TrimRight(plain(s), " \n")
	return view[strings.LastIndex(view, "\n")+1:]
}

// TestCreateHidesPages checks the form does not show the list's page.
func TestCreateHidesPages(t *testing.T) {
	many := &catalog{}
	for i := range 40 {
		many.repos = append(many.repos, metadata.Repo{Name: strings.Repeat("r", i+1)})
	}
	s := newScreen(many)
	if !strings.Contains(plain(s), "p.1") {
		t.Fatalf("no page indicator to hide:\n%s", plain(s))
	}
	if s = drive.Press(s, "n"); strings.Contains(plain(s), "p.1") {
		t.Errorf("the form shows the list's page:\n%s", plain(s))
	}
	if s = drive.Press(s, "esc"); !strings.Contains(plain(s), "p.1") {
		t.Errorf("back on the list, no page indicator:\n%s", plain(s))
	}
}

// TestPastes checks the search and the new repository's form take what is
// pasted, and the list does not.
func TestPastes(t *testing.T) {
	c := &catalog{repos: []metadata.Repo{{Name: "team-one", Path: "a"}, {Name: "solo", Path: "b"}}}
	s := newScreen(c)
	s = drive.Send(s, tea.PasteMsg{Content: "n"})
	if s.m.creating || s.m.filtering {
		t.Fatal("a paste on the list started something")
	}
	s = drive.Send(drive.Press(s, ":"), tea.PasteMsg{Content: "team\n"})
	s = drive.Press(s, "enter")
	if s.m.query != "team" {
		t.Errorf("searched for %q, want the pasted query", s.m.query)
	}
	s = drive.Send(drive.Press(s, "n"), tea.PasteMsg{Content: "pasted-name"})
	s = drive.Press(s, "enter")
	if len(c.created) != 1 || c.created[0].Name != "pasted-name" {
		t.Errorf("created %+v", c.created)
	}
}
