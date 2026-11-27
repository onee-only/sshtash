// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package history_test

import (
	"testing"

	"github.com/onee-only/sshtash/internal/frontend/detail/components/history"
	"github.com/onee-only/sshtash/tests/utils/drive"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// BenchmarkCursor measures one cursor move on a full page, split into the
// update (following the cursor included) and the view it draws.
func BenchmarkCursor(b *testing.B) {
	r, commits := repo(b, git_util.LongHistory)
	m := history.New(b.Context(), styles).SetSize(100, 30)
	m, cmd := m.Load(r, commits[0].Hash)
	m, _ = m.Update(cmd())
	key := drive.Key("j")
	b.Run("update", func(b *testing.B) {
		for b.Loop() {
			m, _ = m.Update(key)
		}
	})
	b.Run("view", func(b *testing.B) {
		for b.Loop() {
			_ = m.View()
		}
	})
}
