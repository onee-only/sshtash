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
	s, err := wish.NewServer(
		wish.WithAddress(net.JoinHostPort(host, port)),
		wish.WithHostKeyPath(hostKeyPath),
		wish.WithMiddleware(
			// Executed in reverse order: logging is outermost, the TUI
			// handler is innermost. Rate limiting / access control
			// middleware will slot in between here later.
			bubbletea.Middleware(teaHandler),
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

// teaHandler maps an SSH session to a Bubble Tea model. It only translates the
// SSH PTY into frontend.Options; all UI logic lives in the transport-agnostic
// model.
func teaHandler(s ssh.Session) (tea.Model, []tea.ProgramOption) {
	pty, _, _ := s.Pty()
	m := frontend.New(frontend.Options{
		Term:   pty.Term,
		Width:  pty.Window.Width,
		Height: pty.Window.Height,
	})
	return m, []tea.ProgramOption{}
}
