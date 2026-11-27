// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package git

import (
	"context"
	"errors"
	"testing"

	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// TestReadsStopWhenCancelled checks that every read gives up on a context
// that is already done, rather than reading the repository.
func TestReadsStopWhenCancelled(t *testing.T) {
	r, b := build(t, git_util.Tagged)
	head := b.Head().String()
	entries, err := r.Tree(t.Context(), head, "")
	if err != nil || len(entries) == 0 {
		t.Fatalf("Tree: %v, %d entries", err, len(entries))
	}
	walk, err := r.Log(t.Context(), head)
	if err != nil {
		t.Fatalf("Log: %v", err)
	}
	defer walk.Close()

	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	for name, read := range map[string]func() error{
		"HeadRef":       func() error { _, err := r.HeadRef(ctx); return err },
		"Branches":      func() error { _, err := r.Branches(ctx); return err },
		"Tags":          func() error { _, err := r.Tags(ctx); return err },
		"Commit":        func() error { _, err := r.Commit(ctx, head); return err },
		"ResolveCommit": func() error { _, err := r.ResolveCommit(ctx, head[:8]); return err },
		"Tree":          func() error { _, err := r.Tree(ctx, head, ""); return err },
		"Blob":          func() error { _, err := r.Blob(ctx, entries[0].Hash, 0); return err },
		"Log":           func() error { _, err := r.Log(ctx, head); return err },
		"LogIter.Next":  func() error { _, err := walk.Next(ctx, 1); return err },
	} {
		if err := read(); !errors.Is(err, context.Canceled) {
			t.Errorf("%s = %v, want context.Canceled", name, err)
		}
	}

	// A walk stopped by its context is over, like one that failed.
	if more, err := walk.Next(t.Context(), 1); err != nil || len(more) != 0 {
		t.Errorf("Next after cancellation = %d commits, %v; want none", len(more), err)
	}
}
