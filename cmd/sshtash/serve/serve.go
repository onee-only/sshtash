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

	"github.com/onee-only/sshtash/cmd/sshtash/storage"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/server"
)

// NewCmd returns the "serve" subcommand.
func NewCmd() *cobra.Command {
	var (
		host        string
		port        string
		hostKeyPath string
		data        string
	)

	cmd := &cobra.Command{
		Use:  "serve",
		Args: cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			return run(cmd.Context(), host, port, hostKeyPath, data)
		},
	}

	cmd.Flags().StringVar(&host, "host", "localhost", "host to listen on")
	cmd.Flags().StringVar(&port, "port", "23234", "port to listen on")
	cmd.Flags().StringVar(&hostKeyPath, "host-key", ".ssh/id_ed25519", "path to the SSH host key")
	cmd.Flags().StringVar(&data, "data", "", storage.FlagUsage)

	return cmd
}

func run(ctx context.Context, host, port, hostKeyPath, data string) error {
	// The catalog and the repositories, on disk under data or else the
	// in-memory stub. One metadata service is shared across all sessions.
	st, err := storage.Open(data) //nolint:contextcheck // one-time startup; no request context exists yet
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

	addr := net.JoinHostPort(host, port)
	s, err := server.New(server.Options{ //nolint:contextcheck // each session runs in its own SSH session context
		Addr:        addr,
		HostKeyPath: hostKeyPath,
		CloneAddr:   addr,
		Repos:       svc,
		Open:        open,
		// Every session may change the catalog: there is no access
		// control yet.
		Manage: repos.New(svc, fs),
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
