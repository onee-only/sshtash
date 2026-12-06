// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package app_test

import (
	"context"
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/app"
	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/config"
	"github.com/onee-only/sshtash/internal/limits"
	"github.com/onee-only/sshtash/internal/repos"
)

// TestApp checks New sets the limits and runs on the storage it is given,
// which Stop closes, started or not; and that what New refuses it closes
// too.
func TestApp(t *testing.T) {
	defer limits.Set(limits.Get())
	cfg := config.Default()
	cfg.Storage.Data = filepath.Join(t.TempDir(), "data")
	cfg.Limits.Pushes = 7
	open := func(t *testing.T) load.Storage {
		t.Helper()
		st, err := load.Open(cfg.Storage.Data)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}

	a, err := app.New(cfg, open(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if got := limits.Get().Pushes; got != 7 {
		t.Errorf("limits.Pushes = %d, want 7", got)
	}
	if err := a.Start(t.Context()); err != nil {
		t.Fatal(err)
	}
	if _, err := repos.New(a.Repos, a.Pool).Create(t.Context(), repos.Change{Name: "kept"}); err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	// Stopped unstarted, the catalog is closed all the same.
	a, err = app.New(cfg, open(t), nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := a.Stop(t.Context()); err != nil {
		t.Fatal(err)
	}

	// A table for a plugin not built in is refused, the catalog closed: it
	// opens again.
	cfg.Plugins = map[string]any{"absent": map[string]any{}}
	if _, err := app.New(cfg, open(t), nil); err == nil {
		t.Fatal("a table for a plugin not built in was taken")
	}
	cfg.Plugins = nil
	a, err = app.New(cfg, open(t), nil)
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}
	defer func() { _ = a.Stop(context.Background()) }()
	if _, err := a.Repos.Get(t.Context(), "kept"); err != nil {
		t.Errorf("not kept: %v", err)
	}
}
