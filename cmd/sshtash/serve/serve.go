// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package serve implements the "sshtash serve" subcommand, which serves the application over SSH.
package serve

import (
	"context"
	"errors"
	"os"
	"os/signal"
	"syscall"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/cmd/sshtash/storage"
	"github.com/onee-only/sshtash/internal/config"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server"
)

// NewCmd returns the "serve" subcommand.
func NewCmd() *cobra.Command {
	cmd := &cobra.Command{
		Use:  "serve",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := Configure(cmd)
			if err != nil {
				return err
			}
			return run(cmd.Context(), cfg)
		},
	}

	d := config.Default()
	f := cmd.Flags()
	f.String("host", d.Server.Host, "host to listen on")
	f.Int("port", d.Server.Port, "port to listen on")
	f.String("host-key", d.Server.HostKey, "path to the SSH host key")
	f.String("public-addr", "", "host:port clients reach the server at, for clone addresses (default: where it listens)")
	f.String("data", "", storage.FlagUsage)
	return cmd
}

// Configure is the configuration cmd, the "serve" subcommand, runs with:
// its configuration file (see conf.Load) with the flags it was given set
// over it, validated.
func Configure(cmd *cobra.Command) (config.Config, error) {
	cfg, err := conf.Load(cmd)
	if err != nil {
		return config.Config{}, err
	}
	f := cmd.Flags()
	for name, to := range map[string]*string{
		"host":        &cfg.Server.Host,
		"host-key":    &cfg.Server.HostKey,
		"public-addr": &cfg.Server.PublicAddr,
		"data":        &cfg.Storage.Data,
	} {
		if f.Changed(name) {
			*to, _ = f.GetString(name)
		}
	}
	if f.Changed("port") {
		cfg.Server.Port, _ = f.GetInt("port")
	}
	return cfg, cfg.Validate()
}

func run(ctx context.Context, cfg config.Config) error {
	// The catalog and the repositories, on disk under the data directory or
	// else the in-memory stub. One metadata service is shared across all
	// sessions.
	st, err := storage.Open(cfg.Storage.Data) //nolint:contextcheck // one-time startup; no request context exists yet
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	fs, svc := st.FS, metadata.NewService(st.Store)

	// Repositories open from the same filesystem the catalog points into;
	// go-git opens are independent per call, so one opener serves every
	// session.
	open := func(repo metadata.Repo) (*git.Repository, error) {
		return git.Open(fs, repo.Path)
	}

	policy, err := cfg.Access.Policy()
	if err != nil {
		return err
	}
	if !policy.HasAdmin() {
		log.Warn("No admin is configured (access.admin_keys, access.admin_addrs): everyone is anonymous")
	}

	s, err := server.New(server.Options{ //nolint:contextcheck // each session runs in its own SSH session context
		Addr:        cfg.Server.Addr(),
		HostKeyPath: cfg.Server.HostKey,
		CloneAddr:   cfg.Server.CloneAddr(),
		Repos:       svc,
		Open:        open,

		HandshakeTimeout: time.Duration(cfg.Server.HandshakeTimeout),
		MaxConns:         cfg.Server.MaxConnections,
		MaxConnsPerAddr:  cfg.Server.MaxConnectionsPerIP,
		IdleTimeout:      time.Duration(cfg.Server.IdleTimeout),
		Access:           policy,
		// Every session may change the catalog: there is no access
		// control yet.
		Manage: repos.New(svc, fs),
	})
	if err != nil {
		return err
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

	log.Info("Starting SSH server", "addr", cfg.Server.Addr(), "clone", cfg.Server.CloneAddr(), "data", cfg.Storage.Data)
	errCh := make(chan error, 1)
	go func() {
		if err := s.ListenAndServe(); err != nil && !errors.Is(err, ssh.ErrServerClosed) {
			errCh <- err
		}
	}()

	select {
	case err := <-errCh:
		return err
	case <-done:
	case <-ctx.Done():
	}

	log.Info("Stopping SSH server")
	// A fresh context is intentional: the incoming ctx may already be
	// cancelled (that is often what triggered shutdown), but we still want to
	// give in-flight sessions a bounded window to drain.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeout))
	defer cancel()
	if err := s.Shutdown(shutdownCtx); err != nil && !errors.Is(err, ssh.ErrServerClosed) { //nolint:contextcheck
		return err
	}
	return nil
}
