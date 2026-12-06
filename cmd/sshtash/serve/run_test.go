// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package serve

import (
	"net"
	"strings"
	"testing"

	"github.com/onee-only/sshtash/cmd/sshtash/utils/load"
	"github.com/onee-only/sshtash/internal/utils/config"
)

// TestRunAddrTaken checks run returns, with the error, when it cannot
// listen where it is to.
func TestRunAddrTaken(t *testing.T) {
	l, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = l.Close() }()
	cfg := config.Default()
	cfg.Storage.Data = t.TempDir()
	cfg.Server.Host, cfg.Server.Port = "127.0.0.1", l.Addr().(*net.TCPAddr).Port
	st, err := load.Open(cfg.Storage.Data)
	if err != nil {
		t.Fatal(err)
	}
	if err := run(t.Context(), cfg, st, nil); err == nil || !strings.Contains(err.Error(), "address already in use") {
		t.Errorf("run = %v, want the address in use", err)
	}
}
