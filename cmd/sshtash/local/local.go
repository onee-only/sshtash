// Package local implements the "sshtash local" subcommand, which runs the application in the local terminal.
package local

import (
	tea "charm.land/bubbletea/v2"
	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/internal/frontend"
)

// NewCmd returns the "local" subcommand.
func NewCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "local",
		Short: "Run the application in the local terminal",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			m := frontend.New(frontend.Options{})
			p := tea.NewProgram(
				m,
				tea.WithContext(cmd.Context()),
			)
			_, err := p.Run()
			return err
		},
	}
}
