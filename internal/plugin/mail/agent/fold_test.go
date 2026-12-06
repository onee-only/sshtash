// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package agent

import (
	"testing"

	"github.com/onee-only/sshtash/internal/plugin/mail/internal/api"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// TestFoldName checks the daemon folds a repository's name as sshtash
// does: it finds a repository by the name sshtash has it under.
func TestFoldName(t *testing.T) {
	for _, name := range []string{"proj", "Proj", "MY-Project_2", "ÄÖü", "ǅ", "İstanbul"} {
		if got, want := api.FoldName(name), metadata.FoldName(name); got != want {
			t.Errorf("FoldName(%q) = %q, sshtash's %q", name, got, want)
		}
	}
}
