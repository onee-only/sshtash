// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugintest_test

import (
	"context"
	"errors"
	"testing"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/plugintest"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// heads is a plugin that keeps each repository's HEAD commit, as it is
// told of changes, and refuses pushes to refs/heads/locked.
type heads struct {
	conf struct {
		Refuse string `toml:"refuse"`
	}
}

func (p *heads) Config() any { return &p.conf }

func (p *heads) Start(_ context.Context, h plugin.Host) (plugin.Hooks, error) {
	return plugin.Hooks{
		Changed: func(ctx context.Context, id plugin.RepoID) {
			r, err := h.Open(ctx, id)
			if err != nil {
				return
			}
			ref, err := r.HeadRef(ctx)
			if err != nil {
				return
			}
			_ = h.KV().Update(func(b plugin.Bucket) error { return b.Put([]byte(id), []byte(ref.Hash)) })
		},
		PreReceive: func(_ context.Context, _ plugin.Repo, u plugin.RefUpdate) error {
			if u.Name == p.conf.Refuse {
				return errors.New("locked")
			}
			return nil
		},
	}, nil
}

// TestHarness checks a plugin runs over the harness's repositories, is
// told of them, reads them, keeps what it read, and checks pushes.
func TestHarness(t *testing.T) {
	h := plugintest.New(t)
	before := h.AddRepo("before", git_util.LinearHistory)
	host := h.Start(plugin.Manifest{Name: "heads", New: func() plugin.Plugin { return &heads{} }}, map[string]any{"refuse": "refs/heads/locked"})
	after := h.AddRepo("after", git_util.Tagged)
	h.Settle()

	kept := map[string]string{}
	_ = host.KV().View(func(b plugin.Bucket) error {
		return b.ForEach(nil, func(k, v []byte) error { kept[string(k)] = string(v); return nil })
	})
	for _, r := range []plugin.Repo{before, after} {
		reader, err := host.Open(t.Context(), r.Path)
		if err != nil {
			t.Fatal(err)
		}
		ref, err := reader.HeadRef(t.Context())
		if err != nil {
			t.Fatal(err)
		}
		if kept[r.Path] != ref.Hash {
			t.Errorf("%s: kept %q, want %s", r.Name, kept[r.Path], ref.Hash)
		}
	}
	if err := h.PreReceive("before", plugin.RefUpdate{Name: "refs/heads/locked"}); err == nil || err.Error() != "heads: locked" {
		t.Errorf("PreReceive = %v", err)
	}
	if err := h.PreReceive("before", plugin.RefUpdate{Name: "refs/heads/main"}); err != nil {
		t.Errorf("PreReceive = %v", err)
	}
}
