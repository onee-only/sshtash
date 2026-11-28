// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package repoform_test

import (
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// host stands in for the screen: it keeps what the form tells it.
type host struct {
	m      repoform.Model
	submit []repoform.SubmitMsg
	cancel int
}

func (h host) Update(msg tea.Msg) (host, tea.Cmd) {
	switch msg := msg.(type) {
	case repoform.SubmitMsg:
		h.submit = append(h.submit, msg)
		return h, nil
	case repoform.CancelMsg:
		h.cancel++
		return h, nil
	}
	var cmd tea.Cmd
	h.m, cmd = h.m.Update(msg)
	return h, cmd
}

// focused is a focused form holding name and desc.
func focused(name, desc string) host {
	m, _ := repoform.New(repoform.Styles{}, "create").Fill(name, desc, false).Focus()
	return host{m: m}
}

// typeText types s, a key per character.
func typeText(h host, s string) host {
	for _, c := range s {
		h = drive.Send(h, tea.KeyPressMsg{Code: c, Text: string(c)})
	}
	return h
}

func view(h host) string {
	lines := strings.Split(ansi.Strip(h.m.View()), "\n")
	for i, l := range lines {
		lines[i] = strings.TrimRight(l, " ")
	}
	return strings.Join(lines, "\n")
}

// TestSubmits checks that the fields are typed into, tab moving between
// them, and enter hands them over trimmed, the form waiting meanwhile.
func TestSubmits(t *testing.T) {
	h := focused("", "")
	h = typeText(h, "team-q?")
	h = drive.Press(h, "tab")
	h = typeText(h, "  Quick tool, q to quit  ")
	h = drive.Press(h, "enter")
	// "?" is not a name's character: the form says so instead of saving.
	if len(h.submit) != 0 || h.m.Saving() || !strings.Contains(view(h), "not '?'") {
		t.Fatalf("an invalid name: submitted %+v, saving %v, view:\n%s", h.submit, h.m.Saving(), view(h))
	}

	// The cursor went back to the name: fix it there.
	h = drive.Press(h, "backspace")
	h = drive.Press(h, "enter")
	want := repoform.SubmitMsg{Name: "team-q", Description: "Quick tool, q to quit"}
	if len(h.submit) != 1 || h.submit[0] != want {
		t.Fatalf("submitted %+v, want %+v", h.submit, want)
	}
	if !h.m.Saving() || !strings.Contains(view(h), "Saving…") || len(h.m.Hints()) != 0 {
		t.Errorf("saving %v, hints %v, view:\n%s", h.m.Saving(), h.m.Hints(), view(h))
	}
	// Waiting, it takes no keys, esc neither.
	if h = drive.Press(h, "x", "esc", "enter"); len(h.submit) != 1 || h.cancel != 0 || !h.m.Saving() {
		t.Errorf("while saving: %d submits, %d cancels, saving %v", len(h.submit), h.cancel, h.m.Saving())
	}

	h.m = h.m.Done(nil)
	if h.m.Focused() || h.m.Saving() {
		t.Errorf("saved: focused %v, saving %v; want it blurred", h.m.Focused(), h.m.Saving())
	}
	if h = drive.Press(h, "y"); strings.Contains(view(h), "team-qy") {
		t.Errorf("a blurred form took a key:\n%s", view(h))
	}
}

// TestRefused checks that a refused save shows why and takes keys again.
func TestRefused(t *testing.T) {
	h := drive.Press(focused("taken", "d"), "enter")
	if len(h.submit) != 1 {
		t.Fatalf("submitted %+v", h.submit)
	}
	h.m = h.m.Done(metadata.ErrExists)
	if !h.m.Focused() || h.m.Saving() || !strings.Contains(view(h), "Repository already exists.") {
		t.Fatalf("refused: focused %v, saving %v, view:\n%s", h.m.Focused(), h.m.Saving(), view(h))
	}
	h = drive.Press(typeText(h, "2"), "enter")
	if len(h.submit) != 2 || h.submit[1].Name != "taken2" || strings.Contains(view(h), "exists") {
		t.Errorf("submitted %+v, view:\n%s", h.submit, view(h))
	}
	// Focused again, after esc, the form starts afresh.
	h = drive.Press(h, "enter")
	h.m = h.m.Done(metadata.ErrExists)
	h = drive.Press(h, "esc")
	if h.m, _ = h.m.Focus(); strings.Contains(view(h), "exists") {
		t.Errorf("refocused, the form still shows the last error:\n%s", view(h))
	}

	// Done without a save under way changes nothing.
	h.m = h.m.Done(nil).Done(errors.New("late"))
	if strings.Contains(view(h), "Late") {
		t.Errorf("a late Done showed:\n%s", view(h))
	}
}

// TestChecks checks the name the way the catalog does, before handing it
// over, trimmed.
func TestChecks(t *testing.T) {
	for _, c := range []struct{ name, desc, says string }{
		{"", "", "A name is required."},
		{"a.git", "", "does not end in .git"},
		{"team/project", "", "not '/'"},
	} {
		h := drive.Press(drive.Press(focused(c.name, c.desc), "tab"), "enter")
		if len(h.submit) != 0 || !strings.Contains(view(h), c.says) {
			t.Errorf("%q, %q: submitted %+v, view:\n%s\nwant %q", c.name, c.desc, h.submit, view(h), c.says)
		}
	}
	// The name at fault takes the next keys.
	if h := typeText(drive.Press(drive.Press(focused("", ""), "tab"), "enter"), "z"); !strings.Contains(valueOf(h, "Name"), "z") {
		t.Errorf("typed outside the name at fault:\n%s", view(h))
	}
	if h := drive.Press(focused("  team  ", ""), "enter"); len(h.submit) != 1 || h.submit[0].Name != "team" {
		t.Errorf("submitted %+v, want the name trimmed", h.submit)
	}

	// What the catalog would refuse for its length or its characters does
	// not get into the fields.
	h := drive.Press(focused(strings.Repeat("n", metadata.MaxNameLength+1), strings.Repeat("d", metadata.MaxDescriptionLength+1)+"\x01"), "enter")
	if len(h.submit) != 1 || len(h.submit[0].Name) != metadata.MaxNameLength || len(h.submit[0].Description) != metadata.MaxDescriptionLength {
		t.Errorf("submitted %+v, want both cut to their limits", h.submit)
	}
	if h := drive.Press(typeText(focused("ok", ""), "a\x01b"), "enter"); len(h.submit) != 1 || h.submit[0].Name != "okab" {
		t.Errorf("submitted %+v, want the control character dropped", h.submit)
	}
}

// valueOf is the line under the label of a field: what it holds.
func valueOf(h host, label string) string {
	lines := strings.Split(view(h), "\n")
	for i, l := range lines[:len(lines)-1] {
		if l == label {
			return lines[i+1]
		}
	}
	return ""
}

// TestFields checks moving between the fields both ways, and that esc
// leaves the form, saying so.
func TestFields(t *testing.T) {
	h := focused("", "")
	for _, c := range []struct {
		key, field string
	}{{"tab", "Description"}, {"tab tab", "Name"}, {"shift+tab shift+tab", "Description"}, {"up", "Name"}, {"down", "Description"}} {
		h = typeText(drive.Press(h, strings.Fields(c.key)...), "x")
		if valueOf(h, c.field) != "x" {
			t.Fatalf("after %s typed outside %s:\n%s", c.key, c.field, view(h))
		}
		h = drive.Press(h, "backspace")
	}
	if h = drive.Press(h, "esc"); h.cancel != 1 || h.m.Focused() {
		t.Errorf("esc: %d cancels, focused %v", h.cancel, h.m.Focused())
	}
	if h = drive.Press(h, "esc"); h.cancel != 1 {
		t.Errorf("a blurred form cancelled again")
	}
}

// TestVisibility checks the repository is made private or public in the
// visibility field, switched rather than typed, and the choice handed over.
func TestVisibility(t *testing.T) {
	h := drive.Press(focused("name", ""), "tab", "tab")
	if v := view(h); !strings.Contains(v, "● Public  ○ Private") || !strings.Contains(v, "Anyone can see") {
		t.Fatalf("a fresh form is not public:\n%s", v)
	}
	if !strings.Contains(hints(h), "space switch") {
		t.Errorf("hints = %q, want space offered", hints(h))
	}
	h = typeText(h, "xq?")
	if v := view(h); !strings.Contains(v, "● Public") || valueOf(h, "Name") != "name" || strings.Contains(v, "xq") {
		t.Errorf("keys were typed in the visibility field:\n%s", v)
	}
	for _, key := range []string{"space", "left", "right", "h", "l"} {
		before := view(h)
		if h = drive.Press(h, key); view(h) == before {
			t.Errorf("%s did not switch the visibility", key)
		}
	}
	h = drive.Press(h, "enter")
	want := repoform.SubmitMsg{Name: "name", Private: true}
	if len(h.submit) != 1 || h.submit[0] != want {
		t.Fatalf("submitted %+v, want %+v", h.submit, want)
	}
	if v := view(h); !strings.Contains(v, "○ Public  ● Private") || !strings.Contains(v, "Only the admin") {
		t.Errorf("a private form:\n%s", v)
	}

	m, _ := repoform.New(repoform.Styles{}, "save").Fill("a", "", true).Focus()
	if h := drive.Press(host{m: m}, "enter"); len(h.submit) != 1 || !h.submit[0].Private {
		t.Errorf("filled private, submitted %+v", h.submit)
	}
	if strings.Contains(hints(focused("", "")), "space") {
		t.Error("space is offered outside the visibility field")
	}
}

// hints are the form's hints, as "key desc, ...".
func hints(h host) string {
	var keys []string
	for _, b := range h.m.Hints() {
		keys = append(keys, b.Key+" "+b.Desc)
	}
	return strings.Join(keys, ", ")
}

// TestHints checks the hints name the form's save.
func TestHints(t *testing.T) {
	var keys []string
	for _, b := range focused("", "").m.Hints() {
		keys = append(keys, b.Key+" "+b.Desc)
	}
	if got, want := strings.Join(keys, ", "), "tab next field, enter create, esc cancel"; got != want {
		t.Errorf("hints = %q, want %q", got, want)
	}
}

// underName is the line under the name: what is wrong with it, if
// anything.
func underName(h host) string {
	lines := strings.Split(view(h), "\n")
	for i, l := range lines[:max(len(lines)-2, 0)] {
		if l == "Name" {
			return lines[i+2]
		}
	}
	return ""
}

// TestChecksAsTyped checks the name is checked as it is typed, what is
// wrong said under it, without waiting for enter; an empty name only once
// it is to be saved.
func TestChecksAsTyped(t *testing.T) {
	h := focused("", "")
	if v := view(h); strings.Contains(v, "required") {
		t.Errorf("a fresh form complains:\n%s", v)
	}
	if h = typeText(h, "team-my repo"); !strings.Contains(underName(h), "not ' '") {
		t.Errorf("under the name %q, view:\n%s", underName(h), view(h))
	}
	if len(h.submit) != 0 {
		t.Fatalf("submitted %+v", h.submit)
	}
	// Mended, the complaint goes.
	for range len("repo") + 1 {
		h = drive.Press(h, "backspace")
	}
	if h = typeText(h, "-repo"); underName(h) != "" {
		t.Errorf("a valid name: under it %q", underName(h))
	}
	if h = typeText(h, ".git"); !strings.Contains(underName(h), ".git") {
		t.Errorf("a .git name: under it %q", underName(h))
	}

	h = drive.Press(focused("", ""), "enter")
	if underName(h) != "A name is required." {
		t.Errorf("enter on no name: under it %q", underName(h))
	}
	if h = typeText(h, "a"); underName(h) != "" {
		t.Errorf("typed a name: under it %q", underName(h))
	}

	// A name filled in is checked as soon as the form is focused.
	if h := focused("old name", ""); !strings.Contains(underName(h), "not ' '") {
		t.Errorf("filled with an invalid name: under it %q", underName(h))
	}
	// Moving to the description, the name's complaint stays, under the
	// name alone.
	if h := drive.Press(typeText(focused("", ""), "a b"), "tab"); !strings.Contains(underName(h), "not ' '") || strings.Count(view(h), "not ' '") != 1 {
		t.Errorf("in the description: under the name %q, view:\n%s", underName(h), view(h))
	}
}

// TestRefusalsWhere checks the catalog's refusals of the name show under it,
// with the cursor back in it, and other failures at the end.
func TestRefusalsWhere(t *testing.T) {
	h := drive.Press(focused("taken", ""), "tab", "enter")
	h.m = h.m.Done(metadata.ErrExists)
	if underName(h) != "Repository already exists." {
		t.Errorf("under the name %q, view:\n%s", underName(h), view(h))
	}
	if h = typeText(h, "2"); valueOf(h, "Name") != "taken2" || underName(h) != "" {
		t.Errorf("typed: name %q, under it %q; want the cursor back in the name", valueOf(h, "Name"), underName(h))
	}

	h = drive.Press(focused("fine", ""), "enter")
	h.m = h.m.Done(errors.New("disk full"))
	if lines := strings.Split(view(h), "\n"); underName(h) != "" || lines[len(lines)-1] != "Disk full." {
		t.Errorf("view:\n%s\nwant the failure at the end", view(h))
	}
}

// TestDescriptionRefused checks a description the catalog would refuse is
// said to be under the description, not the name, and kept from being
// saved; and that the catalog refusing it says so there too.
func TestDescriptionRefused(t *testing.T) {
	h := focused("name", "a no-break space")
	h = drive.Press(h, "enter")
	if len(h.submit) != 0 {
		t.Fatalf("submitted %+v", h.submit)
	}
	if name, desc := blocks(view(h)); strings.Contains(name, "print") || !strings.Contains(desc, "print") {
		t.Errorf("the error is not under the description:\n%s", view(h))
	}
	// Typed in the description, the cursor is there.
	if h = typeText(h, "x"); valueOf(h, "Name") != "name" {
		t.Errorf("the cursor is not in the description: name %q", valueOf(h, "Name"))
	}

	// The catalog refuses it.
	m, _ := repoform.New(repoform.Styles{}, "create").Fill("name", "fine", false).Focus()
	h = drive.Press(host{m: m}, "enter")
	h.m = h.m.Fill("name", "a b", false)
	h.m = h.m.Done(fmt.Errorf("%w: description has a character that does not print", metadata.ErrInvalid))
	if name, desc := blocks(view(h)); strings.Contains(name, "print") || !strings.Contains(desc, "does not print") {
		t.Errorf("the catalog's refusal is not under the description:\n%s", view(h))
	}
}

// blocks are the name's and the description's parts of a form's view.
func blocks(v string) (name, desc string) {
	name, rest, _ := strings.Cut(v, "Description")
	desc, _, _ = strings.Cut(rest, "Visibility")
	return name, desc
}

// TestPastes checks text pasted goes into the text field focused, on one
// line, and the name is checked as it would be typed; and that nothing is
// pasted into the visibility field.
func TestPastes(t *testing.T) {
	h := focused("", "")
	h = drive.Send(h, tea.PasteMsg{Content: "has space"})
	if valueOf(h, "Name") != "has space" || !strings.Contains(view(h), "has space\n") {
		t.Errorf("not pasted in the name:\n%s", view(h))
	}
	if name, _ := blocks(view(h)); len(strings.Split(name, "\n")) < 4 {
		t.Errorf("the pasted name is not checked:\n%s", view(h))
	}
	h = drive.Press(h, "tab")
	h = drive.Send(h, tea.PasteMsg{Content: "first line\r\nsecond line\n"})
	if got := valueOf(h, "Description"); got != "first line second line" {
		t.Errorf("description %q, want the lines joined", got)
	}
	h = drive.Press(h, "tab")
	before := view(h)
	if h = drive.Send(h, tea.PasteMsg{Content: "x"}); view(h) != before {
		t.Errorf("pasted into the visibility field:\n%s", view(h))
	}
}
