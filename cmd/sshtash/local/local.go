// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package local implements the "sshtash local" subcommand, which runs the application in the local terminal.
package local

import (
	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/tests/utils/stub"
)

// NewCmd returns the "local" subcommand.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:   "local",
		Short: "Run the application in the local terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			// Until an on-disk catalog and indexer exist, the app is wired to
			// an in-memory stub: fixture repositories and a matching metadata
			// catalog, both held in memory. The same filesystem the catalog
			// points into is what the detail screen opens repositories from.
			fs, store, err := stub.Build()
			if err != nil {
				return err
			}
			svc := metadata.NewService(store)

			open := func(repo metadata.Repo) (detail.Git, error) {
				return git.Open(fs, repo.Path)
			}

			m := frontend.New(frontend.Options{Context: cmd.Context(), Repos: svc, Open: open})
			p := tea.NewProgram(
				m,
				tea.WithContext(cmd.Context()),
			)
			_, err = p.Run()
			return err
		},
	}

	return cmd
}
