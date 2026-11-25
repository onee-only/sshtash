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

	tea "charm.land/bubbletea/v2"
	"charm.land/log/v2"
	"charm.land/ssh"
	"charm.land/wish/v2"
	"charm.land/wish/v2/activeterm"
	"charm.land/wish/v2/bubbletea"
	"charm.land/wish/v2/logging"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/frontend"
	"github.com/onee-only/sshtash/internal/frontend/detail"
	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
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
	// Its listings run on a per-session background context bounded by the
	// program lifecycle rather than the server's ctx, which is why
	// contextcheck is suppressed on the handler below.
	fs, store, err := stub.Build() //nolint:contextcheck // one-time startup build; no request context exists yet
	if err != nil {
		return err
	}
	svc := metadata.NewService(store)

	// The detail screen opens repositories from the same filesystem the
	// catalog points into. The opener is shared across sessions; go-git opens
	// are independent per call.
	open := func(repo metadata.Repo) (detail.Git, error) {
		return git.Open(fs, repo.Path)
	}

	s, err := wish.NewServer(
		wish.WithAddress(net.JoinHostPort(host, port)),
		wish.WithHostKeyPath(hostKeyPath),
		wish.WithMiddleware(
			// Executed in reverse order: logging is outermost, the TUI
			// handler is innermost. Rate limiting / access control
			// middleware will slot in between here later.
			bubbletea.Middleware(teaHandler(svc, open, remoteAddr(host, port))), //nolint:contextcheck // per-session loads use a background context by design
			activeterm.Middleware(), // Bubble Tea apps usually require a PTY.
			logging.Middleware(),
		),
	)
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

// remoteAddr returns the clone address for a repository served by this
// server. Git transport is not implemented yet, so nothing answers at this
// address; it is the address the server will serve repositories at once it is.
func remoteAddr(host, port string) func(metadata.Repo) string {
	base := "ssh://" + net.JoinHostPort(host, port)
	return func(repo metadata.Repo) string {
		return base + "/" + repo.Path + ".git"
	}
}

// teaHandler returns a bubbletea.Handler that maps an SSH session to a Bubble
// Tea model. The metadata service is shared across sessions (it is safe for
// concurrent use); the handler only translates the SSH PTY into
// frontend.Options. All UI logic lives in the transport-agnostic model.
func teaHandler(svc *metadata.Service, open detail.Opener, addr func(metadata.Repo) string) bubbletea.Handler {
	return func(s ssh.Session) (tea.Model, []tea.ProgramOption) {
		pty, _, _ := s.Pty()
		m := frontend.New(frontend.Options{
			Term:       pty.Term,
			Width:      pty.Window.Width,
			Height:     pty.Window.Height,
			Repos:      svc,
			Open:       open,
			RemoteAddr: addr,
		})
		return m, []tea.ProgramOption{}
	}
}
