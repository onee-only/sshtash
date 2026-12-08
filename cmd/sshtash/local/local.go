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

	"github.com/onee-only/sshtash/cmd/sshtash/utils/app"
	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// closeTimeout is how long, as the TUI ends, the changes it was making
// are waited for.
const closeTimeout = 30 * time.Second

// NewCmd returns the "local" subcommand.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Run the application in the local terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The TUI has the terminal: logs would draw over it.
			l := load.New(cmd, log.New(io.Discard))
			cfg, err := l.Config()
			if err != nil {
				return err
			}
			st, err := l.Storage(cfg)
			if err != nil {
				return err
			}
			a, err := app.New(cfg, st, l.Logger())
			if err != nil {
				return err
			}
			defer func() { //nolint:contextcheck // stopping, whatever ended the command
				stopping, cancel := context.WithTimeout(context.Background(), closeTimeout)
				defer cancel()
				if err := a.Stop(stopping); err != nil {
					log.Warn("Plugins still running after the timeout were left")
				}
			}()
			if err := a.Start(cmd.Context()); err != nil {
				return err
			}

			plugins := a.Plugins
			m := frontend.New(frontend.Options{
				Context: cmd.Context(),
				Source:  cfg.SourceURL,
				Repos:   a.Repos,
				// The detail screen opens repositories from the
				// filesystem the catalog points into.
				Open: func(repo metadata.Repo) (detail.Git, error) {
					return a.Pool.Open(repo.Path)
				},
				// Whoever runs sshtash locally has its data: they are the
				// admin.
				Private:    true,
				Manage:     plugins.Manager(),
				Tabs:       plugins.Tabs,
				Labels:     plugins.Labels,
				Relabeled:  plugins.Relabeled,
				Sections:   plugins.Sections,
				FileSize:   int64(cfg.Limits.FileSize),
				RenderSize: int64(cfg.Limits.RenderSize),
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

	load.Data(cmd)
	return cmd
}
