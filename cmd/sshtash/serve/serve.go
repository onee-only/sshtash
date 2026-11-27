// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package serve implements the "sshtash serve" subcommand, which serves the application over SSH.
package serve

import (
	"context"
	"errors"
	"net"
	"os"
	"os/signal"
	"syscall"
	"time"

	"charm.land/log/v2"
	"charm.land/ssh"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/server"
	"github.com/onee-only/sshtash/tests/utils/stub"
)

// NewCmd returns the "serve" subcommand.
func NewCmd() *cobra.Command {
	var (
		host        string
		port        string
		hostKeyPath string
	)

	cmd := &cobra.Command{
		Use:  "serve",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), host, port, hostKeyPath)
		},
	}

	cmd.Flags().StringVar(&host, "host", "localhost", "host to listen on")
	cmd.Flags().StringVar(&port, "port", "23234", "port to listen on")
	cmd.Flags().StringVar(&hostKeyPath, "host-key", ".ssh/id_ed25519", "path to the SSH host key")

	return cmd
}

func run(ctx context.Context, host, port, hostKeyPath string) error {
	// Until an on-disk catalog and indexer exist, the app is wired to an
	// in-memory stub: fixture repositories and a matching metadata catalog,
	// both held in memory. One metadata service is shared across all sessions.
	fs, store, err := stub.Build() //nolint:contextcheck // one-time startup build; no request context exists yet
	if err != nil {
		return err
	}
	svc := metadata.NewService(store)

	// Repositories open from the same filesystem the catalog points into;
	// go-git opens are independent per call, so one opener serves every
	// session.
	open := func(repo metadata.Repo) (*git.Repository, error) {
		return git.Open(fs, repo.Path)
	}

	addr := net.JoinHostPort(host, port)
	s, err := server.New(server.Options{ //nolint:contextcheck // per-session loads use a background context by design
		Addr:        addr,
		HostKeyPath: hostKeyPath,
		CloneAddr:   addr,
		Repos:       svc,
		Open:        open,
	})
	if err != nil {
		return err
	}

	done := make(chan os.Signal, 1)
	signal.Notify(done, os.Interrupt, syscall.SIGINT, syscall.SIGTERM)

	log.Info("Starting SSH server", "host", host, "port", port)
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
	shutdownCtx, cancel := context.WithTimeout(context.Background(), 30*time.Second)
	defer cancel()
	if err := s.Shutdown(shutdownCtx); err != nil && !errors.Is(err, ssh.ErrServerClosed) { //nolint:contextcheck
		return err
	}
	return nil
}
