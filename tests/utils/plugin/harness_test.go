// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package plugin_util_test

import (
	"context"
	"errors"
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
	plugin_util "github.com/onee-only/sshtash/tests/utils/plugin"
)

// heads is a plugin that keeps each repository's HEAD commit, as it is
// told of changes, and refuses pushes to refs/heads/locked.
type heads struct {
	conf struct {
		Refuse string `toml:"refuse"`
	}
}

func (p *heads) Config() any { return &p.conf }

func (p *heads) Start(_ context.Context, h api.Host) (plugin.Hooks, error) {
	return plugin.Hooks{
		Changed: func(ctx context.Context, id api.RepoID, _ api.Changes) {
			r, err := h.Open(ctx, id)
			if err != nil {
				return
			}
			ref, err := r.HeadRef(ctx)
			if err != nil {
				return
			}
			_ = h.KV().Update(func(b api.Bucket) error { return b.Put([]byte(id), []byte(ref.Hash)) })
		},
		PreReceive: func(_ context.Context, _ api.Repo, u api.RefUpdate) error {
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
	h := plugin_util.New(t)
	before := h.AddRepo("before", plugin_util.Linear)
	host := h.Start(plugin.Manifest{Name: "heads", New: func() plugin.Plugin { return &heads{} }}, map[string]any{"refuse": "refs/heads/locked"})
	after := h.AddRepo("after", plugin_util.Tagged)
	h.Settle()

	kept := map[string]string{}
	_ = host.KV().View(func(b api.Bucket) error {
		return b.ForEach(nil, func(k, v []byte) error { kept[string(k)] = string(v); return nil })
	})
	for _, r := range []api.Repo{before, after} {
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
	if err := h.PreReceive("before", api.RefUpdate{Name: "refs/heads/locked"}); err == nil || err.Error() != "heads: locked" {
		t.Errorf("PreReceive = %v", err)
	}
	if err := h.PreReceive("before", api.RefUpdate{Name: "refs/heads/main"}); err != nil {
		t.Errorf("PreReceive = %v", err)
	}
}

// TestOwnFixture checks a repository a test makes itself, at the directory
// it is given, is catalogued and read as any other.
func TestOwnFixture(t *testing.T) {
	h := plugin_util.New(t)
	host := h.Start(plugin.Manifest{Name: "heads", New: func() plugin.Plugin { return &heads{} }}, nil)
	var made string
	repo := h.AddRepo("own", func(dir string) error {
		made = dir
		return plugin_util.Branched(dir)
	})
	if filepath.Base(made) != repo.Path {
		t.Errorf("made at %q, catalogued at %q", made, repo.Path)
	}
	r, err := host.Open(t.Context(), repo.Path)
	if err != nil {
		t.Fatal(err)
	}
	if ref, err := r.HeadRef(t.Context()); err != nil || ref.Full != "refs/heads/feature/widget" {
		t.Errorf("HEAD %+v, %v", ref, err)
	}
}
