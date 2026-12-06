// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

//go:build plugin_mirror || plugin_all

package mirror

import (
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/mirror/agent"
)

func init() { plugin.Register(plugin.Manifest{Name: agent.Name, New: agent.New}) }
