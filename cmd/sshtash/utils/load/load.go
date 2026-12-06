// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package load loads what the subcommands run with: their configuration,
// from the file --config or else SSHTASH_CONFIG names (the defaults without
// either) with the flags given set over it, and the storage on disk it
// names.
package load

import (
	"os"

	"charm.land/log/v2"
	"github.com/spf13/cobra"
	"github.com/spf13/pflag"

	"github.com/onee-only/sshtash/internal/utils/config"
)

const (
	// ConfigFlag names the configuration file, on the root command.
	ConfigFlag = "config"
	// Env names the configuration file when ConfigFlag is not given.
	Env = "SSHTASH_CONFIG"
)

// Register adds ConfigFlag to root, for every subcommand.
func Register(root *cobra.Command) {
	root.PersistentFlags().String(ConfigFlag, "", "path to a TOML configuration file (or "+Env+"); flags given override it")
}

// Loader loads what a subcommand, cmd, runs with.
type Loader struct {
	cmd *cobra.Command
	log *log.Logger
}

// New is a Loader for cmd, logging through logger (nil for the default).
func New(cmd *cobra.Command, logger *log.Logger) *Loader {
	if logger == nil {
		logger = log.Default()
	}
	return &Loader{
		cmd: cmd,
		log: logger,
	}
}

// Logger is what l logs through, for what the subcommand runs.
func (l *Loader) Logger() *log.Logger { return l.log }

// Config is the configuration the subcommand runs with: its file, or the
// defaults without one, with the flags bound to it (String, Int) that were
// given set over it, validated.
func (l *Loader) Config() (config.Config, error) {
	cfg := config.Default()
	if path := l.Path(); path != "" {
		var err error
		if cfg, err = config.Load(path); err != nil {
			return config.Config{}, err
		}
		l.log.Debug("Configuration loaded", "file", path)
	}
	l.cmd.Flags().Visit(func(f *pflag.Flag) {
		if b, ok := f.Value.(binding); ok {
			b.apply(&cfg)
		}
	})
	return cfg, cfg.Validate()
}

// Path is the configuration file the subcommand runs with, "" for none:
// ConfigFlag, else Env.
func (l *Loader) Path() string {
	if f := l.cmd.Flag(ConfigFlag); f != nil && f.Changed {
		return f.Value.String()
	}
	return os.Getenv(Env)
}

// Storage opens the storage under cfg's data directory (see Open).
func (l *Loader) Storage(cfg config.Config) (Storage, error) {
	st, err := Open(cfg.Storage.Data)
	if err == nil {
		l.log.Debug("Storage opened", "data", cfg.Storage.Data)
	}
	return st, err
}
