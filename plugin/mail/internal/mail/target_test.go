// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mail

import (
	"context"
	"maps"
	"testing"

	"github.com/onee-only/sshtash/plugin"
	pluginapi "github.com/onee-only/sshtash/plugin/api"
	"github.com/onee-only/sshtash/plugin/mail/internal/api"
	plugin_util "github.com/onee-only/sshtash/tests/utils/plugin"
)

// counting is a Reader counting the histories walked.
type counting struct {
	pluginapi.Reader
	logs int
}

func (c *counting) Log(ctx context.Context, rev string) (*pluginapi.LogIter, error) {
	c.logs++
	return c.Reader.Log(ctx, rev)
}

// idle is a plugin that does nothing: for its Host.
type idle struct{}

func (idle) Config() any { return nil }
func (idle) Start(context.Context, pluginapi.Host) (plugin.Hooks, error) {
	return plugin.Hooks{}, nil
}

// TestBehinds checks how far a branch is past a base is walked once, and
// what is not found is known not to be.
func TestBehinds(t *testing.T) {
	h := plugin_util.New(t)
	repo := h.AddRepo("proj", plugin_util.Linear)
	host := h.Start(plugin.Manifest{Name: "idle", New: func() plugin.Plugin { return idle{} }}, nil)
	r, err := host.Open(t.Context(), repo.Path)
	if err != nil {
		t.Fatal(err)
	}
	head, err := r.HeadRef(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	it, err := r.Log(t.Context(), head.Hash)
	if err != nil {
		t.Fatal(err)
	}
	commits, err := it.Next(t.Context(), 10)
	if err != nil || len(commits) < 3 {
		t.Fatalf("%d commits: %v", len(commits), err)
	}
	c := &counting{Reader: r}
	var b behinds
	for range 3 {
		if n := b.of(t.Context(), repo.Path, c, head, commits[2].Hash[:12]); n != 2 {
			t.Fatalf("behind %d, want 2", n)
		}
		if n := b.of(t.Context(), repo.Path, c, head, "0123456789ab"); n != -1 {
			t.Fatalf("behind an unknown base %d", n)
		}
	}
	if c.logs != 2 {
		t.Errorf("walked %d times, want 2", c.logs)
	}
	if n := b.of(t.Context(), repo.Path, c, head, ""); n != -1 || c.logs != 2 {
		t.Errorf("no base: %d, walked %d", n, c.logs)
	}
}

// TestNewer checks a list of counts asked for before an event does not
// take back what the event told.
func TestNewer(t *testing.T) {
	listed := map[pluginapi.RepoID]api.Counts{"a": {Issues: 1}, "b": {Issues: 1}}
	now := map[pluginapi.RepoID]api.Counts{"a": {Issues: 2}, "b": {Issues: 5}}
	told := map[pluginapi.RepoID]uint64{"a": 7, "b": 3}
	got := newer(listed, now, told, 5) // asked after b's event, before a's
	if want := (map[pluginapi.RepoID]api.Counts{"a": {Issues: 2}, "b": {Issues: 1}}); !maps.Equal(got, want) {
		t.Errorf("%v, want %v", got, want)
	}
}
