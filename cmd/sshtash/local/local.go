// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package local implements the "sshtash local" subcommand, which runs the application in the local terminal.
package local

import (
	"context"
	"io"
	"time"

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/cmd/sshtash/storage"
	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/limits"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
)

// closeTimeout is how long, as the TUI ends, the changes it was making
// are waited for.
const closeTimeout = 30 * time.Second

// NewCmd returns the "local" subcommand.
func NewCmd() *cobra.Command {
	var data string
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Run the application in the local terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The catalog and the repositories, on disk under the data
			// directory. The same filesystem the catalog points into is
			// what the detail screen opens repositories from.
			cfg, err := conf.Load(cmd)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("data") {
				cfg.Storage.Data = data
			}
			// Before any of the work they bound is done.
			limits.Set(cfg.Limits.Limits())
			st, err := storage.Open(cfg.Storage.Data)
			if err != nil {
				return err
			}
			defer func() { _ = st.Close() }()
			fs, svc := st.FS, metadata.NewService(st.Store)

			pool := git.NewPool(fs, 0)
			open := func(repo metadata.Repo) (detail.Git, error) {
				return pool.Open(repo.Path)
			}

			plugins, err := pluginhost.New(plugin.Registered(), pluginhost.Options{
				Mode: api.Local, Tables: cfg.Plugins, ConfigDir: conf.Dir(cmd),
				Repos: svc, Pool: pool, Data: cfg.Storage.Data,
				// The TUI has the terminal: the plugins' logs would draw
				// over it.
				Logger: log.New(io.Discard),
			})
			if err != nil {
				return err
			}
			if err := plugins.Start(cmd.Context()); err != nil {
				return err
			}
			defer func() { //nolint:contextcheck // stopping, whatever ended the command
				stopping, cancel := context.WithTimeout(context.Background(), closeTimeout)
				defer cancel()
				_ = plugins.Stop(stopping)
			}()

			m := frontend.New(frontend.Options{
				Context: cmd.Context(),
				Source:  cfg.SourceURL,
				Repos:   svc,
				Open:    open,
				// Whoever runs sshtash locally has its data: they are the
				// admin.
				Private:   true,
				Manage:    plugins.Manager(),
				Tabs:      plugins.Tabs,
				Labels:    plugins.Labels,
				Relabeled: plugins.Relabeled,
				Settings:  plugins.Settings,
			})
			p := tea.NewProgram(
				m,
				tea.WithContext(cmd.Context()),
			)
			_, err = p.Run()
			// What the TUI was changing is done before the catalog is
			// closed.
			closing, cancel := context.WithTimeout(context.Background(), closeTimeout) //nolint:contextcheck // stopping, whatever ended the command
			defer cancel()
			_ = plugins.Manager().Close(closing)
			return err
		},
	}

	cmd.Flags().StringVar(&data, "data", "", storage.FlagUsage)
	return cmd
}
