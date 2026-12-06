// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

//go:build plugin_mail || plugin_all

package mail

import (
	"github.com/onee-only/sshtash/internal/plugin"
	"github.com/onee-only/sshtash/internal/plugin/mail/agent"
)

func init() { plugin.Register(plugin.Manifest{Name: agent.Name, New: agent.New}) }
