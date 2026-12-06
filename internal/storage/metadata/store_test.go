// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package metadata_test

import (
	"path/filepath"
	"testing"

	"github.com/onee-only/sshtash/internal/storage/metadata"
	"github.com/onee-only/sshtash/internal/storage/metadata/storetest"
)

// TestBoltStore checks BoltStore keeps the Store contract.
func TestBoltStore(t *testing.T) {
	storetest.Run(t, func(t *testing.T) metadata.Store {
		s, err := metadata.OpenBolt(filepath.Join(t.TempDir(), "sshtash.db"))
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = s.Close() })
		return s
	})
}
