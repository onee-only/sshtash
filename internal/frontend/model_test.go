// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package frontend

import (
	"context"
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/assets/license"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/hello"
	"github.com/onee-only/sshtash/internal/frontend/index"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server/conn/access"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/address"
	"github.com/onee-only/sshtash/tests/utils/drive"
	"github.com/onee-only/sshtash/tests/utils/stub"
)

// openStub builds the root model over the stub catalog, sized 100×30, and
// runs it past the hello screen to the repository index.
func openStub(t *testing.T) Model {
	t.Helper()
	m, _ := openManaged(t)
	return m
}

// openManaged is openStub able to change the catalog, through the Manager
// it returns.
func openManaged(t *testing.T) (Model, *repos.Manager) {
	t.Helper()
	return openManagedWith(t, func(m *repos.Manager) Manager { return m })
}

// openManagedWith is openManaged changing the catalog through wrap's
// Manager, around the real one.
func openManagedWith(t *testing.T, wrap func(*repos.Manager) Manager) (Model, *repos.Manager) {
	t.Helper()
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatalf("stub: %v", err)
	}
	svc := metadata.NewService(store)
	manage := repos.New(svc, git.NewPool(fs, git.Limits{}))
	m := New(Options{
		Context: t.Context(),
		Repos:   svc,
		Private: true,
		Open:    func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
		Manage:  wrap(manage),
		RemoteAddr: func(r metadata.Repo) string {
			return "ssh://example/" + r.Name + ".git"
		},
	})
	tm := drive.Run(tea.Model(m), m.Init())
	tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
	tm = drive.Press(tm, "enter")
	if m = tm.(Model); m.screen != screenIndex {
		t.Fatalf("screen %d after enter, want the index", m.screen)
	}
	return m, manage
}

func plain(m tea.Model) string { return ansi.Strip(m.View().Content) }

// TestResizeReachesDetail opens a repository and resizes the terminal: the
// detail screen must be laid out at the new size.
func TestResizeReachesDetail(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "enter").(Model)
	if m.screen != screenDetail {
		t.Fatalf("screen %d after enter on the index, want detail", m.screen)
	}
	for _, size := range []tea.WindowSizeMsg{{Width: 120, Height: 40}, {Width: 80, Height: 24}} {
		m = drive.Send(tea.Model(m), size).(Model)
		if lines := strings.Split(m.View().Content, "\n"); len(lines) != size.Height {
			t.Errorf("at %dx%d the detail screen has %d lines", size.Width, size.Height, len(lines))
		}
	}
}

// TestBackLeavesDetail checks q on the detail screen returns to the index
// rather than quitting.
func TestBackLeavesDetail(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "enter", "q").(Model)
	if m.screen != screenIndex || !strings.Contains(plain(m), "Repositories") {
		t.Fatalf("after q: screen %d, want the index:\n%s", m.screen, plain(m))
	}
}

// TestEscAndQStepBack checks esc and q go a step back from the index to the
// hello screen, and from the hello screen out, but are text while the index
// takes search input.
func TestEscAndQStepBack(t *testing.T) {
	for _, key := range []string{"esc", "q"} {
		m := drive.Press(tea.Model(openStub(t)), key).(Model)
		if m.screen != screenHello {
			t.Fatalf("%s on the index: screen %d, want hello", key, m.screen)
		}
		if _, cmd := m.Update(drive.Key(key)); cmd == nil || cmd() != tea.Quit() {
			t.Errorf("%s on the hello screen did not quit", key)
		}
		if m = drive.Press(tea.Model(m), "enter").(Model); m.screen != screenIndex {
			t.Errorf("enter after %s: screen %d, want the index again", key, m.screen)
		}
	}

	m := drive.Press(tea.Model(openStub(t)), ":", "q").(Model)
	if m.screen != screenIndex || !m.index.Typing() {
		t.Errorf("q while searching: screen %d, filtering %v; want it typed", m.screen, m.index.Typing())
	}
	if m = drive.Press(tea.Model(m), "esc").(Model); m.screen != screenIndex || m.index.Typing() {
		t.Errorf("esc while searching: screen %d, filtering %v; want the search closed", m.screen, m.index.Typing())
	}
}

// TestCreateOpensRepository checks that a repository created on the index
// opens, empty, and is listed on the way back; and that esc and q are typed
// into the form, not taken as a step back.
func TestCreateOpensRepository(t *testing.T) {
	m, _ := openManaged(t)
	tm := drive.Type(drive.Press(tea.Model(m), "n"), "fresh-q")
	if m = tm.(Model); m.screen != screenIndex || !m.index.Typing() {
		t.Fatalf("q in the form: screen %d, typing %v", m.screen, m.index.Typing())
	}
	if m = drive.Press(tm, "enter").(Model); m.screen != screenDetail || !strings.Contains(plain(m), "fresh-q") || !strings.Contains(plain(m), "not initialized") {
		t.Fatalf("after creating: screen %d, view:\n%s", m.screen, plain(m))
	}
	m = drive.Press(tea.Model(m), "q", ":").(Model)
	m = drive.Type(tea.Model(m), "fresh").(Model)
	if m = drive.Press(tea.Model(m), "enter").(Model); !strings.Contains(plain(m), "fresh-q") {
		t.Errorf("back on the index the new repository is not listed:\n%s", plain(m))
	}

	if m = drive.Press(tea.Model(m), "n", "esc").(Model); m.screen != screenIndex || m.index.Typing() {
		t.Errorf("esc in the form: screen %d, typing %v; want the form closed", m.screen, m.index.Typing())
	}
}

// TestPrivate checks the private repositories are listed only with
// Options.Private.
func TestPrivate(t *testing.T) {
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatalf("stub: %v", err)
	}
	svc := metadata.NewService(store)
	if _, err := repos.New(svc, git.NewPool(fs, git.Limits{})).Create(t.Context(), repos.Change{Name: "hidden-one", Private: true}); err != nil {
		t.Fatal(err)
	}
	for _, private := range []bool{false, true} {
		m := New(Options{Context: t.Context(), Repos: svc, Private: private})
		tm := drive.Run(tea.Model(m), m.Init())
		tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
		tm = drive.Press(tm, "enter", ":")
		tm = drive.Press(drive.Type(tm, "hidden"), "enter")
		if got := strings.Contains(plain(tm), "hidden-one"); got != private {
			t.Errorf("Private %v: listed %v:\n%s", private, got, plain(tm))
		}
	}
}

// TestPrivateSinceListed checks a repository made private after it was
// listed does not open for those who may not see it: it is gone for them.
func TestPrivateSinceListed(t *testing.T) {
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatalf("stub: %v", err)
	}
	svc, pool := metadata.NewService(store), git.NewPool(fs, git.Limits{})
	manage := repos.New(svc, pool)
	if _, err := manage.Create(t.Context(), repos.Change{Name: "turning-private"}); err != nil {
		t.Fatal(err)
	}
	for _, private := range []bool{false, true} {
		m := New(Options{
			Context: t.Context(), Repos: svc, Private: private,
			Open: func(r metadata.Repo) (detail.Git, error) { return pool.Open(r.Path) },
		})
		tm := drive.Run(tea.Model(m), m.Init())
		tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
		tm = drive.Press(tm, "enter", ":")
		tm = drive.Press(drive.Type(tm, "turning"), "enter")
		if _, err := manage.Update(t.Context(), "turning-private", repos.Change{Name: "turning-private", Private: true}); err != nil {
			t.Fatal(err)
		}
		tm = drive.Press(tm, "enter")
		opened := strings.Contains(plain(tm), "This repository is not initialized.")
		if opened != private {
			t.Errorf("Private %v: opened %v:\n%s", private, opened, plain(tm))
		}
		if _, err := manage.Update(t.Context(), "turning-private", repos.Change{Name: "turning-private"}); err != nil {
			t.Fatal(err)
		}
	}
}

// TestSelectedOnIndexOnly checks a repository asked for on the index is
// not opened once the user has left it.
func TestSelectedOnIndexOnly(t *testing.T) {
	m := openStub(t)
	m = drive.Press(tea.Model(m), "esc").(Model) // back to the hello screen
	if m.screen != screenHello {
		t.Fatalf("on screen %v", m.screen)
	}
	m = drive.Send(tea.Model(m), index.SelectedMsg{Repo: metadata.Repo{Name: "late", Path: "repo"}}).(Model)
	if m.screen != screenHello {
		t.Errorf("a late selection opened a repository: screen %v", m.screen)
	}
}

// TestBackRelists checks that the index lists the catalog again when the
// detail screen is left, as it may have changed meanwhile.
func TestBackRelists(t *testing.T) {
	m, manage := openManaged(t)
	m = drive.Press(tea.Model(m), "enter").(Model)
	if _, err := manage.Create(t.Context(), repos.Change{Name: "made-meanwhile"}); err != nil {
		t.Fatal(err)
	}
	if m = drive.Press(tea.Model(m), "q").(Model); !strings.Contains(plain(m), "made-meanwhile") {
		t.Errorf("after leaving the detail screen the index is not listed again:\n%s", plain(m))
	}
}

// createAndOpen creates the repository name on the index and opens it, on
// its Manage tab.
func createAndOpen(t *testing.T, name string) Model {
	t.Helper()
	m, _ := openManaged(t)
	return createIn(t, m, name)
}

// createIn is createAndOpen on m.
func createIn(t *testing.T, m Model, name string) Model {
	t.Helper()
	tm := drive.Press(drive.Type(drive.Press(tea.Model(m), "n"), name), "enter", "tab")
	if m = tm.(Model); m.screen != screenDetail || !strings.Contains(plain(m), "Deleting a repository") {
		t.Fatalf("screen %d, view:\n%s", m.screen, plain(m))
	}
	return m
}

// TestRenameFollowsAddress checks a rename on the Manage tab gives the
// detail screen the new name's clone address, and is listed on the way
// back.
func TestRenameFollowsAddress(t *testing.T) {
	tm := tea.Model(createAndOpen(t, "named"))
	tm = drive.Press(drive.Type(drive.Press(tm, "e"), "-2"), "enter")
	_, cmd := tm.Update(drive.Key("c"))
	if cmd == nil || !strings.Contains(fmt.Sprint(cmd()), "ssh://example/named-2.git") {
		t.Errorf("c after the rename did not copy the new address")
	}
	if tm = drive.Press(tm, "q", ":"); !strings.Contains(plain(drive.Press(drive.Type(tm, "named"), "enter")), "named-2") {
		t.Errorf("the renamed repository is not listed:\n%s", plain(tm))
	}
}

// TestDeleteReturnsToIndex checks a deletion on the Manage tab returns to
// the index, which says so and no longer lists it.
func TestDeleteReturnsToIndex(t *testing.T) {
	tm := tea.Model(createAndOpen(t, "doomed"))
	tm = drive.Press(drive.Type(drive.Press(tm, "D"), "doomed"), "enter")
	m := tm.(Model)
	if m.screen != screenIndex || !strings.Contains(plain(m), "Deleted doomed.") {
		t.Fatalf("screen %d, view:\n%s", m.screen, plain(m))
	}
	if strings.Contains(strings.ReplaceAll(plain(m), "Deleted doomed.", ""), "doomed") {
		t.Errorf("the deleted repository is still listed:\n%s", plain(m))
	}
}

// leavingStorage deletes from the catalog but reports the storage left.
type leavingStorage struct{ *repos.Manager }

func (l leavingStorage) Delete(ctx context.Context, name string) error {
	if err := l.Manager.Delete(ctx, name); err != nil {
		return err
	}
	return fmt.Errorf("%w: disk", repos.ErrStorageLeft)
}

// TestDeleteStorageLeft checks the index says when a deleted repository's
// storage stayed.
func TestDeleteStorageLeft(t *testing.T) {
	m, _ := openManagedWith(t, func(m *repos.Manager) Manager { return leavingStorage{m} })
	tm := tea.Model(createIn(t, m, "stuck"))
	tm = drive.Press(drive.Type(drive.Press(tm, "D"), "stuck"), "enter")
	if m = tm.(Model); m.screen != screenIndex || !strings.Contains(plain(m), "Deleted stuck, but its storage could not be removed.") {
		t.Errorf("screen %d, view:\n%s", m.screen, plain(m))
	}
}

// TestLabelsShown checks the plugins' labels reach both screens: the tag by
// the name in the index, the note by the name on the repository's screen,
// both for the viewer as they are.
func TestLabelsShown(t *testing.T) {
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatal(err)
	}
	svc := metadata.NewService(store)
	var viewers []access.Viewer
	labels := func(_ context.Context, repos []metadata.Repo, v access.Viewer) map[string][]ext.Label {
		viewers = append(viewers, v)
		out := map[string][]ext.Label{}
		for _, r := range repos {
			out[r.Path] = []ext.Label{{Tag: "mirror", Note: "Mirror of https://example.com/" + r.Name}}
		}
		return out
	}
	m := New(Options{
		Context: t.Context(), Repos: svc, Private: true, Labels: labels,
		Open: func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Run(tea.Model(m), m.Init())
	tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
	tm = drive.Press(tm, "enter")
	if !strings.Contains(plain(tm), "(mirror)") {
		t.Fatalf("no tag in the index:\n%s", plain(tm))
	}
	tm = drive.Press(tm, "enter")
	if !strings.Contains(plain(tm), "Mirror of https://example.com/") {
		t.Errorf("no note on the repository's screen:\n%s", plain(tm))
	}
	for _, v := range viewers {
		if !v.Admin {
			t.Errorf("asked for %+v, not the admin", v)
		}
	}
}

// TestLicensesFromHello checks l on the hello screen lists what sshtash is
// built with, a notice opens from the list, and esc or q go back a step at
// a time, to the hello screen, which says where the source is.
func TestLicensesFromHello(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "esc").(Model)
	if !strings.Contains(plain(m), "Source: "+license.Source) {
		t.Errorf("hello screen without the source:\n%s", plain(m))
	}
	if m = drive.Press(tea.Model(m), "l").(Model); m.screen != screenLicenses || !strings.Contains(plain(m), "Licenses") {
		t.Fatalf("after l: screen %d:\n%s", m.screen, plain(m))
	}
	if !strings.Contains(plain(m), "> Go") {
		t.Errorf("the list does not start with Go:\n%s", plain(m))
	}
	if m = drive.Press(tea.Model(m), "enter").(Model); !strings.Contains(plain(m), "The Go Authors") {
		t.Errorf("Go's notice:\n%s", plain(m))
	}
	if lines := strings.Split(m.View().Content, "\n"); len(lines) != 30 {
		t.Errorf("a notice is %d lines high, want 30", len(lines))
	}
	if m = drive.Press(tea.Model(m), "q").(Model); m.screen != screenLicenses || !strings.Contains(plain(m), "> Go") {
		t.Errorf("q on a notice: screen %d:\n%s", m.screen, plain(m))
	}
	if m = drive.Press(tea.Model(m), "esc").(Model); m.screen != screenHello {
		t.Errorf("esc on the list: screen %d, want hello", m.screen)
	}
}

// TestHelloDoneLate checks enter on the hello screen, answered once the
// user has gone on to the licenses, does not take them from it.
func TestHelloDoneLate(t *testing.T) {
	m := drive.Press(tea.Model(openStub(t)), "esc").(Model)
	m = drive.Press(tea.Model(m), "l").(Model)
	if tm, _ := m.Update(hello.DoneMsg{}); tm.(Model).screen != screenLicenses {
		t.Errorf("screen %d, want the licenses still", tm.(Model).screen)
	}
}

// openAt builds the root model over the stub catalog, sized 100×30, opening
// at target, as the admin if private.
func openAt(t *testing.T, target address.Target, private bool) Model {
	t.Helper()
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatalf("stub: %v", err)
	}
	svc := metadata.NewService(store)
	if _, err := repos.New(svc, git.NewPool(fs, git.Limits{})).Create(t.Context(), repos.Change{Name: "Hidden", Private: true}); err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Context: t.Context(), Repos: svc, Private: private, Target: &target,
		Open: func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Send(tea.Model(m), tea.WindowSizeMsg{Width: 100, Height: 30})
	return drive.Run(tm, m.Init()).(Model)
}

// TestTarget checks an address opens the repository it names, in any case,
// past the hello screen and at what it names, and back goes to the index;
// and one not there to be seen opens the index, saying so.
func TestTarget(t *testing.T) {
	m := openAt(t, address.Target{Repo: "TAGGED", Rev: "v0.1.0", Path: "version.txt"}, false)
	if m.screen != screenDetail || !strings.Contains(plain(m), "0.1.0") || !strings.Contains(plain(m), "version.txt") {
		t.Fatalf("screen %d, want tagged's version.txt at v0.1.0:\n%s", m.screen, plain(m))
	}
	if m = drive.Press(tea.Model(m), "q", "q").(Model); m.screen != screenIndex || !strings.Contains(plain(m), "tagged") {
		t.Errorf("back: screen %d, want the index, listed:\n%s", m.screen, plain(m))
	}

	for _, tc := range []struct {
		name    string
		private bool
		opens   bool
	}{{"nope", true, false}, {"hidden", false, false}, {"hidden", true, true}} {
		m := openAt(t, address.Target{Repo: tc.name}, tc.private)
		switch {
		case tc.opens && m.screen != screenDetail:
			t.Errorf("%s, private %v: screen %d, want it open", tc.name, tc.private, m.screen)
		case !tc.opens && (m.screen != screenIndex || !strings.Contains(plain(m), fmt.Sprintf("There is no repository %q.", tc.name))):
			t.Errorf("%s, private %v: screen %d, want the index saying so:\n%s", tc.name, tc.private, m.screen, plain(m))
		}
	}
}

// TestTargetLate checks the repository an address names, found once the
// user has gone elsewhere, takes them from nowhere; and the hello screen,
// first shown then, asks the terminal its questions and has them
// answered.
func TestTargetLate(t *testing.T) {
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatal(err)
	}
	m := New(Options{
		Context: t.Context(), Repos: metadata.NewService(store), Target: &address.Target{Repo: "tagged"},
		Open: func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Send(tea.Model(m), tea.WindowSizeMsg{Width: 100, Height: 30})
	h := drive.Hold(tm, m.Init())
	h.Press("esc") // to the hello screen, as the target is looked for
	if got := h.Model().(Model); got.screen != screenHello || !got.greeted {
		t.Fatalf("esc: screen %d, the terminal asked %v", got.screen, got.greeted)
	}
	if got := h.Model().(Model); !strings.Contains(plain(got), "(querying…)") {
		t.Fatalf("the hello screen, first shown:\n%s", plain(got))
	}
	h.Send(tea.TerminalVersionMsg{Name: "termy 1.0"})
	m = h.Settle().(Model)
	if m.screen != screenHello {
		t.Errorf("the target, found late, took the user to screen %d", m.screen)
	}
	if !strings.Contains(plain(m), "termy 1.0") {
		t.Errorf("the hello screen's answer is lost:\n%s", plain(m))
	}
}

// TestIndexRelabeledFromDetail checks the index is told its tags may have
// changed while a repository's screen is shown, and waits again: else it
// would never be told again.
func TestIndexRelabeledFromDetail(t *testing.T) {
	fs, store, err := stub.Build()
	if err != nil {
		t.Fatal(err)
	}
	var waiting []tea.Msg // what each wait would reply, in turn
	m := New(Options{
		Context: t.Context(), Repos: metadata.NewService(store), Private: true,
		Labels: func(context.Context, []metadata.Repo, access.Viewer) map[string][]ext.Label { return nil },
		Relabeled: func(_ context.Context, msg tea.Msg) tea.Cmd {
			waiting = append(waiting, msg)
			return nil
		},
		Open: func(r metadata.Repo) (detail.Git, error) { return git.Open(fs, r.Path) },
	})
	tm := drive.Run(tea.Model(m), m.Init())
	tm = drive.Send(tm, tea.WindowSizeMsg{Width: 100, Height: 30})
	tm = drive.Press(tm, "enter", "enter")
	if tm.(Model).screen != screenDetail {
		t.Fatalf("screen %d, want detail", tm.(Model).screen)
	}
	indexes := func() (n int, last tea.Msg) {
		for _, msg := range waiting {
			if strings.HasPrefix(fmt.Sprintf("%T", msg), "index.") {
				n, last = n+1, msg
			}
		}
		return n, last
	}
	n, msg := indexes()
	if n != 1 {
		t.Fatalf("the index waits %d times, want once: %v", n, waiting)
	}
	drive.Send(tm, msg)
	if again, _ := indexes(); again != 2 {
		t.Errorf("told while the repository's screen is shown, the index waits %d times, want again", again)
	}
}
