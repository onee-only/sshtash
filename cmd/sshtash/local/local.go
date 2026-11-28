// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package local implements the "sshtash local" subcommand, which runs the application in the local terminal.
package local

import (
	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/cmd/sshtash/storage"
	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
)

// NewCmd returns the "local" subcommand.
func NewCmd() *cobra.Command {
	var data string
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Run the application in the local terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// The catalog and the repositories, on disk under the data
			// directory or else the in-memory stub. The same filesystem the catalog points
			// into is what the detail screen opens repositories from.
			cfg, err := conf.Load(cmd)
			if err != nil {
				return err
			}
			if cmd.Flags().Changed("data") {
				cfg.Storage.Data = data
			}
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

			m := frontend.New(frontend.Options{
				Context: cmd.Context(),
				Repos:   svc,
				Open:    open,
				// Whoever runs sshtash locally has its data: they are the
				// admin.
				Private: true,
				Manage:  repos.New(svc, pool),
			})
			p := tea.NewProgram(
				m,
				tea.WithContext(cmd.Context()),
			)
			_, err = p.Run()
			return err
		},
	}

	cmd.Flags().StringVar(&data, "data", "", storage.FlagUsage)
	return cmd
}
