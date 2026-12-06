// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package main

// The plugins, each imported for its registration (see package plugin): a
// plugin's package is empty unless sshtash is built with its tag,
// plugin_<name>, or plugin_all, so importing it here puts nothing in the
// binary but what was asked for. Every internal/plugin/<name> with a
// register.go is imported, by name (TestPluginsImported, in tests/plugins,
// checks).
//
//	import _ "github.com/onee-only/sshtash/internal/plugin/<name>"

import (
	_ "github.com/onee-only/sshtash/internal/plugin/mail"
	_ "github.com/onee-only/sshtash/internal/plugin/mirror"
)
