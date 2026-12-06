// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"context"
	"fmt"
	"strings"
	"testing"
	"time"

	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// BenchmarkView draws a page of repositories whose descriptions run far past
// the row, so each is truncated.
func BenchmarkView(b *testing.B) {
	repos := make([]metadata.Repo, 40)
	for i := range repos {
		repos[i] = metadata.Repo{
			Name:        fmt.Sprintf("team/project-%02d", i),
			Description: strings.Repeat("a description that goes on and on ", 20),
			Created:     time.Date(2026, 1, 1, 0, 0, 0, 0, time.UTC),
			LastUpdate:  time.Now().Add(-time.Duration(i) * time.Hour),
		}
	}
	m := New(func(context.Context, metadata.ListOptions) ([]metadata.Repo, error) { return repos, nil })
	m = m.SetSize(120, 40)
	m, _ = m.Update(m.Init()())
	for b.Loop() {
		_ = m.View()
	}
}
