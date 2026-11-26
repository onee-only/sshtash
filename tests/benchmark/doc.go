// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package benchmark measures the application end to end: the root Bubble Tea
// model driven without a terminal (see tests/utils/drive) over fixture
// repositories read through internal/git, every frame drawn as a real program
// would. Benchmarks of a single package live next to it.
//
// Run them with make bench, or go test -run '^$' -bench . ./tests/benchmark.
package benchmark
