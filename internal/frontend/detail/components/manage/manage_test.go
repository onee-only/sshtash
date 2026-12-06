// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package manage_test

import (
	"context"
	"errors"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/manage"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// editor records what it is asked, and answers with err.
type editor struct {
	updates []string // "name → new name: description", " (private)" if so
	deletes []string
	err     error
}

func (e *editor) Update(_ context.Context, name string, c repos.Change) (metadata.Repo, error) {
	u := name + " → " + c.Name + ": " + c.Description
	if c.Private {
		u += " (private)"
	}
	e.updates = append(e.updates, u)
	if e.err != nil {
		return metadata.Repo{}, e.err
	}
	return metadata.Repo{Name: c.Name, Path: "id.git", Description: c.Description, Private: c.Private}, nil
}

func (e *editor) Delete(_ context.Context, name string) error {
	e.deletes = append(e.deletes, name)
	return e.err
}

// host stands in for the screen: it keeps what the tab tells it.
type host struct {
	m       manage.Model
	updated []metadata.Repo
	deleted []manage.DeletedMsg
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	switch msg := msg.(type) {
	case manage.UpdatedMsg:
		h.updated = append(h.updated, msg.Repo)
		return h, nil
	case manage.DeletedMsg:
		h.deleted = append(h.deleted, msg)
		return h, nil
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(msg)
	return h, cmd
}

var repo = metadata.Repo{Name: "team-project", Path: "id.git", Description: "A project."}

func newHost(t *testing.T, e manage.Editor) host {
	return host{m: manage.New(t.Context(), manage.Styles{}, e, repo).SetSize(100, 1<<20)}
}

func typeText(h host, s string) host {
	for _, c := range s {
		h = drive.Send(h, tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	return h
}

func view(h host) string { return ansi.Strip(h.m.View()) }

func hints(h host) string {
	var s []string
	for _, b := range h.m.Hints() {
		s = append(s, b.Key+" "+b.Desc)
	}
	return strings.Join(s, ", ")
}

// clear empties the focused field.
func clear(h host) host {
	for range metadata.MaxNameLength {
		h = drive.Press(h, "backspace")
	}
	return h
}

// TestShows checks the tab shows the repository and is offered only with an
// Editor.
func TestShows(t *testing.T) {
	h := newHost(t, &editor{})
	v := view(h)
	if !h.m.Available() || !strings.Contains(v, "team-project") || !strings.Contains(v, "A project.") || !strings.Contains(v, "Delete") {
		t.Errorf("available %v, view:\n%s", h.m.Available(), v)
	}
	// Each value is under its label.
	if !strings.Contains(v, "Name\nteam-project\n") || !strings.Contains(v, "Description\nA project.") || !strings.Contains(v, "Visibility\nPublic\nAnyone can") {
		t.Errorf("values not under their labels:\n%s", v)
	}
	if h.m.Typing() || hints(h) != "e edit, D delete" {
		t.Errorf("typing %v, hints %q", h.m.Typing(), hints(h))
	}
	if manage.New(t.Context(), manage.Styles{}, nil, repo).Available() {
		t.Error("available without an Editor")
	}
	bare := manage.New(t.Context(), manage.Styles{}, &editor{}, metadata.Repo{Name: "bare"})
	if !strings.Contains(ansi.Strip(bare.View()), "none") {
		t.Errorf("no description is not said:\n%s", ansi.Strip(bare.View()))
	}
}

// TestEdits checks e opens the form filled in, which takes every key, and
// saving renames and redescribes through the Editor.
func TestEdits(t *testing.T) {
	e := &editor{}
	h := drive.Press(newHost(t, e), "e")
	if !h.m.Typing() || !strings.Contains(hints(h), "enter save") || !strings.Contains(view(h), "team-project") {
		t.Fatalf("e: typing %v, hints %q, view:\n%s", h.m.Typing(), hints(h), view(h))
	}
	h = typeText(clear(h), "renamed-q")
	h = drive.Press(h, "tab")
	h = typeText(clear(h), "New D e")
	h = drive.Press(h, "enter")
	if len(e.updates) != 1 || e.updates[0] != "team-project → renamed-q: New D e" {
		t.Fatalf("updates %q", e.updates)
	}
	if len(h.updated) != 1 || h.updated[0].Name != "renamed-q" || h.m.Typing() {
		t.Fatalf("updated %+v, typing %v", h.updated, h.m.Typing())
	}
	if v := view(h); !strings.Contains(v, "renamed-q") || !strings.Contains(v, "New D e") {
		t.Errorf("after saving:\n%s", v)
	}
	// The next edit and delete are of the repository as renamed.
	h = drive.Press(h, "e", "tab", "tab", "space", "enter")
	if len(e.updates) != 2 || e.updates[1] != "renamed-q → renamed-q: New D e (private)" {
		t.Errorf("updates %q", e.updates)
	}
	if v := view(h); !strings.Contains(v, "Visibility\nPrivate\nOnly the admin") {
		t.Errorf("made private:\n%s", v)
	}
	// The form opens on what the repository is: private, kept so.
	h = drive.Press(h, "e", "enter")
	if len(e.updates) != 3 || e.updates[2] != "renamed-q → renamed-q: New D e (private)" {
		t.Errorf("updates %q", e.updates)
	}
}

// TestEditRefused checks a refused save stays in the form, saying why, and
// that esc leaves it unsaved.
func TestEditRefused(t *testing.T) {
	e := &editor{err: metadata.ErrExists}
	h := drive.Press(newHost(t, e), "enter", "enter")
	if len(e.updates) != 1 || len(h.updated) != 0 || !h.m.Typing() || !strings.Contains(view(h), "Repository already exists.") {
		t.Fatalf("updates %q, updated %+v, typing %v, view:\n%s", e.updates, h.updated, h.m.Typing(), view(h))
	}
	if h = drive.Press(h, "esc"); h.m.Typing() || !strings.Contains(view(h), "team-project") {
		t.Errorf("esc: typing %v, view:\n%s", h.m.Typing(), view(h))
	}
}

// TestDeletes checks D asks for the repository's name, deleting only once
// it is typed exactly.
func TestDeletes(t *testing.T) {
	e := &editor{}
	h := drive.Press(newHost(t, e), "D")
	if !h.m.Typing() || !strings.Contains(view(h), "Type team-project to delete it") || hints(h) != "enter delete, esc cancel" {
		t.Fatalf("D: typing %v, hints %q, view:\n%s", h.m.Typing(), hints(h), view(h))
	}
	h = drive.Press(typeText(h, "team-projec"), "enter")
	if len(e.deletes) != 0 || !strings.Contains(view(h), "Type the repository's name, team-project, to delete it.") {
		t.Fatalf("a wrong name: deletes %q, view:\n%s", e.deletes, view(h))
	}
	h = drive.Press(typeText(h, "t"), "enter")
	if len(e.deletes) != 1 || e.deletes[0] != "team-project" || len(h.deleted) != 1 || h.deleted[0].Err != nil || h.deleted[0].Repo.Name != "team-project" {
		t.Fatalf("deletes %q, deleted %+v", e.deletes, h.deleted)
	}
}

// TestPastes checks the name confirming a deletion, and the form's fields,
// take what is pasted; and nothing is pasted while the tab is only shown.
func TestPastes(t *testing.T) {
	e := &editor{}
	h := drive.Send(newHost(t, e), tea.PasteMsg{Content: "x"})
	if h.m.Typing() {
		t.Fatal("a paste started something")
	}
	h = drive.Send(drive.Press(h, "D"), tea.PasteMsg{Content: "team-project\n"})
	if h = drive.Press(h, "enter"); len(e.deletes) != 1 {
		t.Errorf("the pasted name did not confirm: deletes %q, view:\n%s", e.deletes, view(h))
	}

	h = drive.Press(newHost(t, e), "e", "tab")
	h = drive.Send(h, tea.PasteMsg{Content: " pasted"})
	if h = drive.Press(h, "enter"); len(e.updates) != 1 || e.updates[0] != "team-project → team-project: A project. pasted" {
		t.Errorf("updates %q", e.updates)
	}
}

// TestDeleteStorageLeft checks a repository whose storage stayed counts as
// deleted, the screen told why.
func TestDeleteStorageLeft(t *testing.T) {
	e := &editor{err: errors.Join(repos.ErrStorageLeft, errors.New("disk"))}
	h := drive.Press(typeText(drive.Press(newHost(t, e), "D"), "team-project"), "enter")
	if len(h.deleted) != 1 || !errors.Is(h.deleted[0].Err, repos.ErrStorageLeft) {
		t.Errorf("deleted %+v", h.deleted)
	}
}

// TestDeleteRefused checks a refused delete says why and can be retried or
// cancelled; and that a fresh confirmation starts empty.
func TestDeleteRefused(t *testing.T) {
	e := &editor{err: metadata.ErrNotFound}
	h := drive.Press(typeText(drive.Press(newHost(t, e), "D"), "team-project"), "enter")
	if len(h.deleted) != 0 || !h.m.Typing() || !strings.Contains(view(h), "Repository not found.") {
		t.Fatalf("deleted %+v, typing %v, view:\n%s", h.deleted, h.m.Typing(), view(h))
	}
	if h = drive.Press(h, "enter"); len(e.deletes) != 2 {
		t.Errorf("retried: deletes %q", e.deletes)
	}
	if h = drive.Press(h, "esc"); h.m.Typing() || strings.Contains(view(h), "Type ") {
		t.Errorf("esc: typing %v, view:\n%s", h.m.Typing(), view(h))
	}
	if h = drive.Press(h, "D"); strings.Contains(view(h), "not found") || strings.Contains(view(h), "team-projectteam") {
		t.Errorf("D again:\n%s\nwant an empty confirmation", view(h))
	}
	if h = drive.Press(typeText(h, "team-project"), "enter"); len(e.deletes) != 3 {
		t.Errorf("deletes %q, want the confirmation to have started empty", e.deletes)
	}
}

// TestBusy checks that while a save or a delete is under way the tab takes
// no keys, and drops an answer it no longer waits for.
func TestBusy(t *testing.T) {
	e := &editor{}
	h := drive.Press(newHost(t, e), "D")
	h = typeText(h, "team-project")
	h, cmd := h.Update(drive.Key("enter"))
	if !strings.Contains(view(h), "Deleting…") || hints(h) != "" {
		t.Fatalf("under way: hints %q, view:\n%s", hints(h), view(h))
	}
	replies := drive.Replies(cmd)
	if h = drive.Press(h, "esc"); !h.m.Typing() || !strings.Contains(view(h), "Deleting…") {
		t.Errorf("esc while deleting: typing %v, view:\n%s", h.m.Typing(), view(h))
	}
	if h = drive.Press(h, "enter"); len(e.deletes) != 1 {
		t.Errorf("enter while deleting: deletes %q", e.deletes)
	}
	// A tab on another repository drops the answer.
	elsewhere := typeText(drive.Press(host{m: manage.New(t.Context(), manage.Styles{}, e, metadata.Repo{Name: "other"})}, "D"), "other")
	elsewhere, _ = elsewhere.Update(drive.Key("enter")) // under way, its own answer not delivered
	for _, r := range replies {
		elsewhere = drive.Send(elsewhere, r)
	}
	if len(elsewhere.deleted) != 0 || !strings.Contains(view(elsewhere), "Deleting…") {
		t.Errorf("a tab on another repository took the answer: deleted %+v, view:\n%s", elsewhere.deleted, view(elsewhere))
	}
	for _, r := range replies {
		h = drive.Send(h, r)
	}
	if len(h.deleted) != 1 {
		t.Fatalf("deleted %+v", h.deleted)
	}
	// A second answer is not waited for.
	for _, r := range replies {
		h = drive.Send(h, r)
	}
	if len(h.deleted) != 1 {
		t.Errorf("an answer not waited for deleted again: %+v", h.deleted)
	}

	// A save's answer is for the repository it saved: a tab on another
	// drops it.
	h = drive.Press(newHost(t, e), "e")
	h, cmd = h.Update(drive.Key("enter"))
	var answers []tea.Msg
	for _, r := range drive.Replies(cmd) {
		var next tea.Cmd
		h, next = h.Update(r) // the form's submit, which starts the save
		answers = append(answers, drive.Replies(next)...)
	}
	other := host{m: manage.New(t.Context(), manage.Styles{}, e, metadata.Repo{Name: "other"})}
	other = drive.Press(other, "e")
	for _, a := range answers {
		other = drive.Send(other, a)
	}
	if len(other.updated) != 0 || !other.m.Typing() {
		t.Errorf("a tab on another repository took the answer: updated %+v, typing %v", other.updated, other.m.Typing())
	}
	for _, a := range answers {
		h = drive.Send(h, a)
	}
	if len(h.updated) != 1 {
		t.Errorf("updated %+v, want the save's own tab to take its answer", h.updated)
	}
}
