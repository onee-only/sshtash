// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package app is what the subcommands run on, of what package load loaded:
// the catalog and the repositories, and the plugins configured, running on
// them.
package app

import (
	"context"

	"charm.land/log/v2"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/host"
	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/utils/config"
)

// App is an open catalog, its repositories and the plugins on them.
type App struct {
	// Repos is the catalog, shared by everything the subcommand runs.
	Repos *metadata.Service
	// Pool is the repositories' handles, opened from the filesystem the
	// catalog points into, one to each shared.
	Pool *git.Pool
	// Plugins is the plugins built in, those configured run from Start.
	Plugins *host.Host

	st load.Storage
}

// New is the App on the catalog and the repositories of st, within the
// limits cfg says, its plugins configured as cfg says and logging through
// logger (nil for the default). The App has st from then: Stop closes it,
// as New does failing.
func New(cfg config.Config, st load.Storage, logger *log.Logger) (*App, error) {
	l := cfg.Limits
	a := &App{
		Repos: metadata.NewService(st.Store),
		Pool: git.NewPool(st.Repos(), git.Limits{
			OpenRepositories: l.OpenRepositories,
			Work:             l.Work,
			Fetches:          l.Fetches,
			Pushes:           l.Pushes,
			RenameLimit:      l.RenameLimit,
		}),
		st: st,
	}

	var err error
	a.Plugins, err = host.New(plugin.Registered(), host.Options{
		Tables:  cfg.Plugins,
		Repos:   a.Repos,
		Pool:    a.Pool,
		Storage: st.Storage,
		Logger:  logger,
	})
	if err != nil {
		_ = st.Close()
		return nil, err
	}
	return a, nil
}

// Start starts the plugins, until Stop. ctx is theirs.
func (a *App) Start(ctx context.Context) error {
	return a.Plugins.Start(ctx)
}

// Stop stops the plugins, giving them until ctx is done, and then closes the
// catalog, whatever Start did. The changes still being made
// (Plugins.Manager().Close) are the subcommand's to wait for first. The
// error is the plugins' not stopping in time.
func (a *App) Stop(ctx context.Context) error {
	err := a.Plugins.Stop(ctx)
	_ = a.st.Close()
	return err
}
