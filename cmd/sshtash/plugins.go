// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

// The plugins, each imported for its registration (see package plugin): a
// plugin's package is empty unless sshtash is built with its tag,
// plugin_<name>, or plugin_all, so importing it here puts nothing in the
// binary but what was asked for. Every plugin/<name> with a register.go is
// imported, by name (TestPluginsImported checks).
//
//	import _ "github.com/onee-only/sshtash/plugin/<name>"

import (
	"fmt"

	"github.com/spf13/cobra"

	"github.com/onee-only/sshtash/cmd/sshtash/conf"
	"github.com/onee-only/sshtash/internal/pluginhost"
	"github.com/onee-only/sshtash/plugin"
	_ "github.com/onee-only/sshtash/plugin/mail"
	_ "github.com/onee-only/sshtash/plugin/mirror"
)

// newPluginsCmd is "sshtash plugins": the plugins built in, and which of
// them the configuration enables, once their tables are checked.
func newPluginsCmd() *cobra.Command {
	return &cobra.Command{
		Use:   "plugins",
		Short: "List the plugins built in, and check those configured",
		Args:  cobra.NoArgs,
		RunE: func(cmd *cobra.Command, _ []string) error {
			cfg, err := conf.Load(cmd)
			if err != nil {
				return err
			}
			built := plugin.Registered()
			host, err := pluginhost.New(built, pluginhost.Options{Tables: cfg.Plugins, ConfigDir: conf.Dir(cmd)})
			if err != nil {
				return err
			}
			out := cmd.OutOrStdout()
			if len(built) == 0 {
				_, err = fmt.Fprintln(out, "No plugins are built in (build with PLUGINS=<name> or PLUGINS=all).")
				return err
			}
			enabled := map[string]bool{}
			for _, name := range host.Enabled() {
				enabled[name] = true
			}
			for _, m := range built {
				state := "off: no [plugins." + m.Name + "] table"
				if enabled[m.Name] {
					state = "on"
				}
				if _, err := fmt.Fprintf(out, "%s\t%s\n", m.Name, state); err != nil {
					return err
				}
			}
			return nil
		},
	}
}
