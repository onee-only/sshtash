// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package conf finds the configuration file the subcommands run with: the
// one --config names, or else SSHTASH_CONFIG. Without either, they run with
// the defaults.
package conf

import (
	"os"
	"path/filepath"

	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/config"
)

const (
	// Flag names the configuration file, on the root command.
	Flag = "config"
	// Env names the configuration file when Flag is not given.
	Env = "SSHTASH_CONFIG"
)

// Register adds Flag to root, for every subcommand.
func Register(root *cobra.Command) {
	root.PersistentFlags().String(Flag, "", "path to a TOML configuration file (or "+Env+"); flags given override it")
}

// Load reads the configuration file cmd runs with, or returns the defaults
// when there is none. The subcommand then sets over it the flags it was
// given (cmd.Flags().Changed) and validates the result.
func Load(cmd *cobra.Command) (config.Config, error) {
	path := Path(cmd)
	if path == "" {
		return config.Default(), nil
	}
	return config.Load(path)
}

// Path is the configuration file cmd runs with, "" for none: Flag, else
// Env.
func Path(cmd *cobra.Command) string {
	if f := cmd.Flag(Flag); f != nil && f.Changed {
		return f.Value.String()
	}
	return os.Getenv(Env)
}

// Dir is the directory relative paths in the configuration file cmd runs
// with are relative to: the file's, or "" without one.
func Dir(cmd *cobra.Command) string {
	if path := Path(cmd); path != "" {
		return filepath.Dir(path)
	}
	return ""
}
