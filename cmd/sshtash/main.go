// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

import (
	"os"

	"charm.land/log/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/local"
	"github.com/onee-only/sshtash/cmd/sshtash/serve"
	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
)

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "sshtash",
		SilenceUsage: true,
	}

	load.Register(root)
	root.AddCommand(local.NewCmd())
	root.AddCommand(serve.NewCmd())

	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		log.Error("sshtash failed", "error", err)
		os.Exit(1)
	}
}
