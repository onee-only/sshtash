// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

import (
	"os"

	"charm.land/log/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/cmd/sshtash/local"
	"github.com/onee-only/sshtash/cmd/sshtash/serve"
)

func newRootCmd() *cobra.Command {
	root := &cobra.Command{
		Use:          "sshtash",
		SilenceUsage: true,
	}

	conf.Register(root)
	root.AddCommand(local.NewCmd())
	root.AddCommand(serve.NewCmd())
	root.AddCommand(newPluginsCmd())

	return root
}

func main() {
	if err := newRootCmd().Execute(); err != nil {
		log.Error("sshtash failed", "error", err)
		os.Exit(1)
	}
}
