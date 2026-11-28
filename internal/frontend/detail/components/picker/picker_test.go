// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package picker_test

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/picker"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

func branch(name string) git.Ref {
	return git.Ref{Name: name, Full: "refs/heads/" + name, Kind: git.RefBranch}
}

func tag(name string) git.Ref {
	return git.Ref{Name: name, Full: "refs/tags/" + name, Kind: git.RefTag}
}

// lookups is a Resolver over a fixed set of commits, recording what it was
// asked.
type lookups struct {
	commits map[string]string // prefix to hash
	asked   []string
}

func (l *lookups) resolve(ctx context.Context, prefix string) (*git.Commit, error) {
	l.asked = append(l.asked, prefix)
	if err := ctx.Err(); err != nil {
		return nil, err
	}
	if h, ok := l.commits[prefix]; ok {
		return &git.Commit{Hash: h}, nil
	}
	return nil, git.ErrResolve
}

// open is a picker 20 lines tall, opened on two branches and two tags.
func open(t *testing.T, seed string, l *lookups) picker.Model {
	t.Helper()
	if l == nil {
		l = &lookups{}
	}
	m := picker.New(t.Context(), picker.Styles{}).SetHeight(20)
	return m.Open(picker.Options{
		Branches: []git.Ref{branch("main"), branch("dev")},
		Tags:     []git.Ref{tag("v1"), tag("main")},
		Loaded:   true,
		Seed:     seed,
		Resolve:  l.resolve,
	})
}

func view(m picker.Model) string { return ansi.Strip(m.View()) }

// picked runs cmd and returns the ref it reports picked.
func picked(t *testing.T, cmd tea.Cmd) (git.Ref, bool) {
	t.Helper()
	for _, msg := range drive.Replies(cmd) {
		if p, ok := msg.(picker.PickedMsg); ok {
			return p.Ref, true
		}
	}
	return git.Ref{}, false
}

func TestOpenOnSeed(t *testing.T) {
	m := open(t, "refs/tags/main", nil)
	if r, _ := m.Selected(); r.Full != "refs/tags/main" {
		t.Errorf("cursor on %s, want the tag main, not the branch", r.Full)
	}
	v := view(m)
	for _, want := range []string{"Branches", "Tags", "  main", "  dev", "  v1", "> main"} {
		if !strings.Contains(v, want) {
			t.Errorf("view lacks %q:\n%s", want, v)
		}
	}
	if strings.Index(v, "Branches") > strings.Index(v, "Tags") {
		t.Errorf("tags listed before branches:\n%s", v)
	}

	if r, _ := open(t, "refs/heads/gone", nil).Selected(); r.Full != "refs/heads/main" {
		t.Errorf("an unlisted seed put the cursor on %s, want the first ref", r.Full)
	}
}

func TestMoveAndPick(t *testing.T) {
	m := open(t, "", nil)
	m = drive.Press(m, "k")                        // already at the top
	m = drive.Press(m, "j", "down", "j", "j", "j") // past the bottom
	if r, _ := m.Selected(); r.Full != "refs/tags/main" {
		t.Fatalf("cursor on %s, want the last ref", r.Full)
	}
	m = drive.Press(m, "up")
	for _, key := range []string{"enter", "space"} {
		got, cmd := m.Update(drive.Key(key))
		if r, ok := picked(t, cmd); !ok || r.Full != "refs/tags/v1" || got.IsOpen() {
			t.Errorf("%s picked %+v (%v), open %v; want v1 and closed", key, r, ok, got.IsOpen())
		}
	}
}

func TestCloseWithoutPicking(t *testing.T) {
	for _, key := range []string{"esc", "q", "b"} {
		m, cmd := open(t, "", nil).Update(drive.Key(key))
		if m.IsOpen() || cmd != nil {
			t.Errorf("%s: open %v, cmd %v; want closed, nothing picked", key, m.IsOpen(), cmd != nil)
		}
		if _, cmd = m.Update(drive.Key("enter")); cmd != nil {
			t.Errorf("a closed picker took enter after %s", key)
		}
	}
}

func TestNotes(t *testing.T) {
	base := picker.New(t.Context(), picker.Styles{}).SetHeight(20)
	bad := errors.New("disk on fire")
	for _, tc := range []struct {
		name string
		o    picker.Options
		want string
	}{
		{"loading", picker.Options{}, "loading branches and tags…"},
		{"none", picker.Options{Loaded: true}, "no branches or tags"},
		{"failed", picker.Options{Loaded: true, Err: bad}, "Failed to list refs:\ndisk on fire"},
		{"partly", picker.Options{Loaded: true, Err: bad, Branches: []git.Ref{branch("main")}}, "(some refs failed to load)"},
		{"title", picker.Options{Loaded: true, Title: "Compare abc against"}, "Compare abc against"},
	} {
		m := base.Open(tc.o)
		if v := view(m); !strings.Contains(v, tc.want) {
			t.Errorf("%s: view lacks %q:\n%s", tc.name, tc.want, v)
		}
		if _, cmd := m.Update(drive.Key("enter")); cmd != nil && len(tc.o.Branches) == 0 {
			t.Errorf("%s: enter picked something", tc.name)
		}
	}
}

// TestRefsArrive checks refs listed while the picker is open replace the
// loading note, the cursor on the seed.
func TestRefsArrive(t *testing.T) {
	m := picker.New(t.Context(), picker.Styles{}).SetHeight(20).Open(picker.Options{Seed: "refs/heads/dev"})
	m = m.SetRefs([]git.Ref{branch("main"), branch("dev")}, nil, true, nil)
	if r, _ := m.Selected(); r.Name != "dev" || strings.Contains(view(m), "loading") {
		t.Errorf("after the refs arrived: cursor on %q:\n%s", r.Name, view(m))
	}
}

// TestScrollFollowsCursor walks a list taller than the picker and checks the
// cursor stays in view, and the picker within its height.
func TestScrollFollowsCursor(t *testing.T) {
	var tags []git.Ref
	for i := range 30 {
		tags = append(tags, tag(fmt.Sprintf("v%02d", i)))
	}
	for _, title := range []string{"", "Compare abc against"} {
		m := picker.New(t.Context(), picker.Styles{}).SetHeight(12).Open(picker.Options{Tags: tags, Loaded: true, Title: title})
		walk := func(key string) {
			for range len(tags) {
				m = drive.Press(m, key)
				r, _ := m.Selected()
				v := view(m)
				if !strings.Contains(v, "> "+r.Name) {
					t.Fatalf("title %q: cursor row %s not in view:\n%s", title, r.Name, v)
				}
				if n := strings.Count(v, "\n") + 1; n > 12 {
					t.Fatalf("title %q: view is %d lines, more than 12", title, n)
				}
			}
		}
		walk("j")
		walk("k")
	}
}

func TestHashLookup(t *testing.T) {
	l := &lookups{commits: map[string]string{"abc1234": "abc1234def"}}
	m := drive.Press(open(t, "", l), ":")
	if !m.Typing() || !strings.Contains(view(m), "Commit") {
		t.Fatalf(": did not open the hash box:\n%s", view(m))
	}
	// Keys the list takes are text now.
	m = drive.Press(m, "q", "b", "j")
	if !m.IsOpen() || !strings.Contains(view(m), "qbj") {
		t.Fatalf("keys not typed:\n%s", view(m))
	}

	// A failed lookup says why, and leaves the box open.
	m = drive.Press(m, "enter")
	if !m.Typing() || !strings.Contains(view(m), "no commit matches") || l.asked[0] != "qbj" {
		t.Fatalf("after a failed lookup of %q:\n%s", l.asked, view(m))
	}

	// esc goes back to the list, and a new box starts empty.
	if m = drive.Press(m, "esc"); m.Typing() || !m.IsOpen() {
		t.Fatalf("esc: typing %v, open %v; want the list", m.Typing(), m.IsOpen())
	}
	m = drive.Press(m, ":")
	m = drive.Send(m, tea.PasteMsg{Content: " abc1234 "})
	got, cmd := m.Update(drive.Key("enter"))
	if !strings.Contains(view(got), "resolving…") {
		t.Errorf("no note while resolving:\n%s", view(got))
	}
	if _, again := got.Update(drive.Key("enter")); again != nil {
		t.Error("enter while resolving looked up again")
	}
	got = drive.Run(got, cmd)
	if len(l.asked) != 2 || l.asked[1] != "abc1234" {
		t.Errorf("asked %q, want the pasted prefix trimmed", l.asked)
	}
	if got.IsOpen() {
		t.Error("the picker stayed open after the lookup")
	}
	// The reply picks the commit (m is the box before the lookup).
	m, cmd = m.Update(drive.Key("enter"))
	for _, reply := range drive.Replies(cmd) {
		m, cmd = m.Update(reply)
	}
	if r, ok := picked(t, cmd); !ok || r != git.CommitRef("abc1234def") {
		t.Errorf("picked %+v (%v), want the commit", r, ok)
	}
}

func TestHashErrors(t *testing.T) {
	for err, want := range map[error]string{
		git.ErrBadPrefix:      "not a commit hash",
		git.ErrAmbiguous:      "ambiguous; type more digits",
		git.ErrResolve:        "no commit matches",
		errors.New("bad sec"): "lookup failed: bad sec",
	} {
		resolve := func(context.Context, string) (*git.Commit, error) { return nil, err }
		m := picker.New(t.Context(), picker.Styles{}).SetHeight(20).Open(picker.Options{Loaded: true, Resolve: resolve})
		if v := view(drive.Press(m, ":", "a", "enter")); !strings.Contains(v, want) {
			t.Errorf("%v: view lacks %q:\n%s", err, want, v)
		}
	}
}

// TestStaleLookupDropped checks a lookup arriving after its box, or the
// picker, was closed picks nothing.
func TestStaleLookupDropped(t *testing.T) {
	l := &lookups{commits: map[string]string{"abc1234": "abc1234def"}}
	for name, leave := range map[string]func(picker.Model) picker.Model{
		"box closed":    func(m picker.Model) picker.Model { return drive.Press(m, "esc") },
		"picker closed": func(m picker.Model) picker.Model { return m.Close() },
		"box reopened":  func(m picker.Model) picker.Model { return drive.Press(m, "esc", ":") },
	} {
		m := drive.Press(open(t, "", l), ":", "a", "b", "c", "1", "2", "3", "4")
		m, cmd := m.Update(drive.Key("enter"))
		late := drive.Replies(cmd)
		m = leave(m)
		for _, msg := range late {
			var cmd tea.Cmd
			if m, cmd = m.Update(msg); cmd != nil {
				t.Errorf("%s: a late lookup picked something", name)
			}
		}
		if strings.Contains(view(m), "resolving") {
			t.Errorf("%s: still resolving:\n%s", name, view(m))
		}
	}
}

// TestLookupInContext checks lookups run in the picker's context.
// TestOtherPickersReplies checks a reply to another picker's lookup,
// another repository's screen opened since, is not taken for its own.
func TestOtherPickersReplies(t *testing.T) {
	theirs := func(context.Context, string) (*git.Commit, error) { return &git.Commit{Hash: "aaaa"}, nil }
	mine := func(context.Context, string) (*git.Commit, error) { return &git.Commit{Hash: "bbbb"}, nil }
	a := picker.New(t.Context(), picker.Styles{}).SetHeight(20).Open(picker.Options{Loaded: true, Resolve: theirs})
	a = drive.Press(a, ":")
	a, _ = a.Update(drive.Key("a"))
	_, late := a.Update(drive.Key("enter"))
	b := picker.New(t.Context(), picker.Styles{}).SetHeight(20).Open(picker.Options{Loaded: true, Resolve: mine})
	b = drive.Press(b, ":")
	b, _ = b.Update(drive.Key("b"))
	b, own := b.Update(drive.Key("enter"))
	if _, cmd := b.Update(late()); cmd != nil {
		if ref, ok := picked(t, cmd); ok {
			t.Fatalf("picked %+v, the other picker's", ref)
		}
	}
	_, cmd := b.Update(own())
	if ref, ok := picked(t, cmd); !ok || ref.Hash != "bbbb" {
		t.Errorf("picked %+v, %v; want its own", ref, ok)
	}
}

func TestLookupInContext(t *testing.T) {
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	l := &lookups{commits: map[string]string{"a": "abc"}}
	m := picker.New(ctx, picker.Styles{}).SetHeight(20).Open(picker.Options{Loaded: true, Resolve: l.resolve})
	if v := view(drive.Press(m, ":", "a", "enter")); !strings.Contains(v, "lookup failed: context canceled") {
		t.Errorf("a lookup in a cancelled context:\n%s", v)
	}
}

func TestHints(t *testing.T) {
	has := func(m picker.Model, key string) bool {
		for _, h := range m.Hints() {
			if h.Key == key {
				return true
			}
		}
		return false
	}
	m := open(t, "", nil)
	if !has(m, ":") || !has(m, "esc/q") {
		t.Errorf("list hints = %+v", m.Hints())
	}
	if m = drive.Press(m, ":"); has(m, ":") || !has(m, "enter") || !has(m, "esc") {
		t.Errorf("box hints = %+v", m.Hints())
	}
}

// TestFitsLongNames checks a ref's name too long for the screen is cut, so
// the commit box stays beside the list, on screen.
func TestFitsLongNames(t *testing.T) {
	long := branch("feature/" + strings.Repeat("very-long-name-", 20))
	m := picker.New(t.Context(), picker.Styles{}).SetHeight(20).SetWidth(100).
		Open(picker.Options{Loaded: true, Branches: []git.Ref{long, branch("main")}})
	for _, typing := range []bool{false, true} {
		if typing {
			m = drive.Press(m, ":")
		}
		v := view(m)
		for _, l := range strings.Split(v, "\n") {
			if w := ansi.StringWidth(l); w > 100 {
				t.Fatalf("typing %v: a line %d wide:\n%s", typing, w, v)
			}
		}
		if !strings.Contains(v, "feature/very-long") || (typing && !strings.Contains(v, "Commit")) {
			t.Errorf("typing %v:\n%s", typing, v)
		}
	}
}

// TestFailedNoteFits checks the note that some refs failed to load is
// within the picker's height, however many refs there are.
func TestFailedNoteFits(t *testing.T) {
	var many []git.Ref
	for i := range 40 {
		many = append(many, branch(fmt.Sprint("b", i)))
	}
	boxed := picker.Styles{Box: lipgloss.NewStyle().Border(lipgloss.RoundedBorder())}
	m := picker.New(t.Context(), boxed).SetHeight(10).
		Open(picker.Options{Loaded: true, Branches: many, Err: errors.New("tags: disk")})
	v := view(m)
	if lines := strings.Split(v, "\n"); len(lines) > 10 || !strings.Contains(v, "some refs failed to load") {
		t.Errorf("%d lines:\n%s", len(lines), v)
	}
}
