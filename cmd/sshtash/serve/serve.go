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
	"github.com/onee-only/sshtash/internal/limits"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/internal/server"
	"github.com/onee-only/sshtash/plugin"
	"github.com/onee-only/sshtash/plugin/api"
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
			return run(cmd.Context(), cfg, conf.Dir(cmd))
		},
	}

	d := config.Default()
	f := cmd.Flags()
	f.String("host", d.Server.Host, "host to listen on")
	f.Int("port", d.Server.Port, "port to listen on")
	f.String("host-key", "", "path to the SSH host key, created if missing (default: host_ed25519 in the data directory)")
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

// run serves as cfg says, read from a file in dir ("" for none).
func run(ctx context.Context, cfg config.Config, dir string) error {
	// Before any of the work they bound is done.
	limits.Set(cfg.Limits.Limits())

	// The catalog and the repositories, on disk under the data directory.
	// One metadata service is shared across all sessions.
	st, err := storage.Open(cfg.Storage.Data) //nolint:contextcheck // one-time startup; no request context exists yet
	if err != nil {
		return err
	}
	defer func() { _ = st.Close() }()
	fs, svc := st.FS, metadata.NewService(st.Store)

	// Repositories open from the same filesystem the catalog points into,
	// one handle to each shared by every session.
	pool := git.NewPool(fs, 0)

	// The plugins built in, those configured running until the server has
	// stopped; they are told of what changes from then.
	plugins, err := pluginhost.New(plugin.Registered(), pluginhost.Options{
		Mode: api.Serve, Tables: cfg.Plugins, ConfigDir: dir,
		Repos: svc, Pool: pool, Data: cfg.Storage.Data,
	})
	if err != nil {
		return err
	}
	if err := plugins.Start(ctx); err != nil {
		return err
	}
	defer stopPlugins(plugins, time.Duration(cfg.Server.ShutdownTimeout)) //nolint:contextcheck // a fresh context, as for the server's shutdown

	manage := plugins.Manager()
	if orphans, err := manage.Orphans(ctx); err != nil {
		log.Warn("Could not look for storage left behind", "error", err)
	} else if len(orphans) > 0 {
		log.Warn("Storage no repository is catalogued at, left behind by a crash perhaps; it can be removed",
			"data", cfg.Storage.Data, "paths", orphans)
	}

	if invalid, clashing, err := svc.Misnamed(ctx); err != nil {
		log.Warn("Could not check the repositories' names", "error", err)
	} else {
		if len(invalid) > 0 {
			log.Warn("Repositories named as no new one may be, by an older sshtash: they work, but are best renamed",
				"names", invalid)
		}
		for _, names := range clashing {
			log.Warn("Repositories whose names differ in case alone: each is found only by its name as written; they are best renamed",
				"names", names)
		}
	}

	policy, err := cfg.Access.Policy()
	if err != nil {
		return err
	}
	if cfg.Server.ListensEverywhere() && cfg.Server.PublicAddr == "" {
		log.Warn("Listening on every address without server.public_addr: the clone addresses shown name "+cfg.Server.Addr()+", which clients cannot reach",
			"host", cfg.Server.Host)
	}
	if !policy.HasAdmin() {
		log.Warn("No admin is configured (access.admin_keys, access.admin_addrs): everyone is anonymous")
	}

	s, err := server.New(server.Options{ //nolint:contextcheck // each session runs in its own SSH session context
		Addr:        cfg.Server.Addr(),
		HostKeyPath: cfg.HostKeyPath(),
		CloneAddr:   cfg.Server.CloneAddr(),
		SourceURL:   cfg.SourceURL,
		Repos:       svc,
		Pool:        pool,

		HandshakeTimeout:   time.Duration(cfg.Server.HandshakeTimeout),
		MaxConns:           cfg.Server.MaxConnections,
		MaxConnsPerAddr:    cfg.Server.MaxConnectionsPerIP,
		MaxSessionsPerConn: cfg.Server.MaxSessionsPerConnection,
		// A connection goes as long without a session as it may take to
		// finish its handshake.
		SessionlessTimeout: time.Duration(cfg.Server.HandshakeTimeout),
		IdleTimeout:        time.Duration(cfg.Server.IdleTimeout),
		GitIdleTimeout:     time.Duration(cfg.Server.GitIdleTimeout),
		Access:             policy,
		// The admin's sessions change the catalog.
		Manage:  manage,
		Plugins: plugins,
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
	// Another interrupt now ends the process at once, as one does.
	signal.Stop(done)

	log.Info("Stopping SSH server", "timeout", time.Duration(cfg.Server.ShutdownTimeout))
	// A fresh context is intentional: the incoming ctx may already be
	// cancelled (that is often what triggered shutdown), but we still want to
	// give in-flight sessions a bounded window to drain.
	shutdownCtx, cancel := context.WithTimeout(context.Background(), time.Duration(cfg.Server.ShutdownTimeout))
	defer cancel()
	err = s.Shutdown(shutdownCtx) //nolint:contextcheck
	// The sessions' changes to the repositories, the TUI's that run on
	// with the sessions ended among them, are done before the catalog is
	// closed; the plugins', stopping next, are refused from now.
	if err := manage.Close(shutdownCtx); err != nil { //nolint:contextcheck // as for the server's shutdown
		log.Warn("Changes to the repositories still being made after the shutdown timeout were left")
	}
	switch {
	case errors.Is(err, context.DeadlineExceeded):
		// Stopped all the same: what was cut is the clients'.
		log.Warn("Sessions still open after the shutdown timeout were cut")
	case err != nil && !errors.Is(err, ssh.ErrServerClosed):
		return err
	}
	return nil
}

// stopPlugins stops the plugins, giving them timeout to.
func stopPlugins(plugins *pluginhost.Host, timeout time.Duration) {
	ctx, cancel := context.WithTimeout(context.Background(), timeout)
	defer cancel()
	if err := plugins.Stop(ctx); err != nil {
		log.Warn("Plugins still running after the shutdown timeout were left")
	}
}
