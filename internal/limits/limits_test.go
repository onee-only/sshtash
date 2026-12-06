// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package limits

import "testing"

func TestSet(t *testing.T) {
	t.Cleanup(func() { current.Store(nil) })
	if Get() != Default() {
		t.Errorf("Get = %+v before Set, want Default", Get())
	}
	l := Default()
	l.FileSize = 5
	Set(l)
	if Get().FileSize != 5 {
		t.Errorf("FileSize = %d after Set, want 5", Get().FileSize)
	}
}

func TestBytes(t *testing.T) {
	for n, want := range map[int64]string{
		1 << 20: "1 MiB", 256 << 10: "256 KiB", 3 << 30: "3 GiB",
		1500: "1500 bytes", 0: "0 bytes", 1<<20 + 1: "1048577 bytes",
	} {
		if got := Bytes(n); got != want {
			t.Errorf("Bytes(%d) = %q, want %q", n, got, want)
		}
	}
}
