// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/go-git/go-billy/v6"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

func newMultiAuthorModel(t *testing.T) Model {
	t.Helper()
	return newModel(t, builder(git_util.MultiAuthor), metadata.Repo{Name: "poem", Path: "repo"})
}

// hashOf is the short hash of the commit with the given subject, from the
// pinned revision's history.
func hashOf(t *testing.T, m Model, subject string) string {
	t.Helper()
	it, err := m.git.Log(context.Background(), m.rev)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	commits, err := it.Next(context.Background(), 100)
	if err != nil {
		t.Fatalf("Next: %v", err)
	}
	for _, c := range commits {
		if c.Subject == subject {
			return git.ShortHash(c.Hash)
		}
	}
	t.Fatalf("no commit %q", subject)
	return ""
}

// TestBlameOpensCommit checks enter on a line moves to the commit that last
// changed it, showing the same file with blame on and the cursor kept, and
// that going back restores the blamed file as it was.
func TestBlameOpensCommit(t *testing.T) {
	m := drive.Press(openPath(t, newMultiAuthorModel(t), "poem.txt"), "a", "j")
	head := m.rev
	bob := hashOf(t, m, "bob edits line two")
	m = drive.Press(m, "enter")
	if git.ShortHash(m.rev) != bob || m.ref.Kind != git.RefCommit || m.file.Path() != "poem.txt" || len(m.back) != 1 {
		t.Fatalf("at %s with %q open, back %d; want poem.txt at bob's commit %s", git.ShortHash(m.rev), m.file.Path(), len(m.back), bob)
	}
	if place := m.file.Place(); !place.Blame || place.Line != 1 || !strings.HasPrefix(lineWith(m, "│ line two"), bob+" Bob") {
		t.Fatalf("at bob's commit: %+v:\n%s", place, plainView(m))
	}
	if strings.Contains(plainView(m), "line four") {
		t.Error("the file shows a line added after the commit")
	}

	// Bob's commit is the one shown now: nowhere to go, and a note says so
	// until the next key.
	if m = drive.Press(m, "space"); git.ShortHash(m.rev) != bob || !strings.Contains(lineWith(m, "/poem.txt"), "Already at "+bob) {
		t.Errorf("space on the shown commit: at %s, path line %q", git.ShortHash(m.rev), lineWith(m, "/poem.txt"))
	}
	if m = drive.Press(m, "j"); strings.Contains(plainView(m), "Already at") {
		t.Error("the note outlived the next key")
	}

	m = drive.Press(m, "k", "esc", "esc")
	if place := m.file.Place(); m.rev != head || place.Path != "poem.txt" || !place.Blame || place.Line != 1 {
		t.Errorf("back at %s with %+v; want the blamed file as left", git.ShortHash(m.rev), place)
	}
}

// TestBlameOpensCommitInPlace checks the commit a line far down a file is
// opened at shows the file scrolled as it was.
func TestBlameOpensCommitInPlace(t *testing.T) {
	var lines []string
	for i := range 80 {
		lines = append(lines, fmt.Sprintf("line %d", i+1))
	}
	text := func() string { return strings.Join(lines, "\n") + "\n" }
	first := text()
	lines[59] = "line 60 edited"
	second := text()
	lines[4] = "line 5 edited"
	m := newModel(t, builder(func(fs billy.Filesystem, rel string) *git_util.Builder {
		return git_util.NewBareRepo(fs, rel).Write("long.txt", first).Commit("first").
			Write("long.txt", second).Commit("edit line 60").
			Write("long.txt", text()).Commit("edit line 5")
	}), metadata.Repo{Name: "long", Path: "repo"})
	m = drive.Press(openPath(t, m, "long.txt"), "a")
	// On line 60, near the top: scrolled past it, then back up.
	for range 74 {
		m = drive.Press(m, "j")
	}
	for range 15 {
		m = drive.Press(m, "k")
	}
	top := strings.Split(plainView(m), "\n")
	edit := hashOf(t, m, "edit line 60")
	if m = drive.Press(m, "enter"); git.ShortHash(m.rev) != edit {
		t.Fatalf("at %s, want %s:\n%s", git.ShortHash(m.rev), edit, plainView(m))
	}
	after := strings.Split(plainView(m), "\n")
	at := func(view []string, s string) int {
		for i, l := range view {
			if strings.Contains(l, s) {
				return i
			}
		}
		return -1
	}
	if a, b := at(top, "│ 60 │"), at(after, "│ 60 │"); a < 0 || a != b {
		t.Errorf("line 60 is on row %d, was on %d:\n%s", b, a, strings.Join(after, "\n"))
	}
}

// blockingBlames holds every blame until its context is done, and reports
// how it ended.
type blockingBlames struct {
	Git
	ended chan error
}

func (b *blockingBlames) Blame(ctx context.Context, _, _ string) ([]git.BlameHunk, error) {
	<-ctx.Done()
	b.ended <- ctx.Err()
	return nil, ctx.Err()
}

// TestLeaveStopsBackgroundWork checks closing the file cancels its running
// blame, and that the screen, once left, starts no more work.
func TestLeaveStopsBackgroundWork(t *testing.T) {
	m := openPath(t, newMultiAuthorModel(t), "poem.txt")
	b := &blockingBlames{Git: m.git, ended: make(chan error, 1)}
	m.git = b
	m = drive.Press(m, "esc")
	m = openPath(t, m, "poem.txt") // read through b

	m, cmd := m.Update(drive.Key("a"))
	go drive.Replies(cmd)
	m = drive.Press(m, "esc")
	select {
	case err := <-b.ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the blame ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("closing the file left its blame running")
	}

	m, cmd = m.Update(drive.Key("esc"))
	if _, ok := cmd().(BackMsg); !ok {
		t.Fatalf("leaving started more than leaving: %T", cmd())
	}
	if _, cmd = m.Update(drive.Key("j")); cmd != nil {
		t.Error("the left screen started background work")
	}
}

// TestPinCancelsFileWork checks moving to another revision cancels the open
// file's blame at once, before the new revision has resolved.
func TestPinCancelsFileWork(t *testing.T) {
	m := newModel(t, moveFixture, metadata.Repo{Name: "move", Path: "repo"})
	b := &blockingBlames{Git: m.git, ended: make(chan error, 1)}
	m.git = b
	m = openPath(t, m, "kept.txt")
	m, cmd := m.Update(drive.Key("a"))
	go drive.Replies(cmd)

	m, cmd = pickWhere(t, drive.Press(m, "b"), isTag).Update(drive.Key("enter"))
	picked := drive.Replies(cmd) // the pick, not the resolution it starts
	if len(picked) != 1 {
		t.Fatalf("enter in the picker yielded %v", picked)
	}
	m.Update(picked[0])
	select {
	case err := <-b.ended:
		if !errors.Is(err, context.Canceled) {
			t.Errorf("the blame ended with %v", err)
		}
	case <-time.After(5 * time.Second):
		t.Fatal("moving to another revision left the file's blame running")
	}
}
