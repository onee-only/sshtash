// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"context"
	"strings"
	"testing"
)

// goSource is about size bytes of Go, split into lines.
func goSource(size int) []string {
	const chunk = "func f(x int) string {\n\tif x > 10 {\n\t\treturn \"big\" // comment\n\t}\n\treturn fmt.Sprintf(\"%d\", x)\n}\n"
	src := strings.Repeat(chunk, size/len(chunk)+1)
	return strings.Split(strings.TrimSuffix(src, "\n"), "\n")
}

// BenchmarkHighlight highlights a source file near the file view's 1 MiB cap,
// reporting how much the painted lines weigh against the source.
func BenchmarkHighlight(b *testing.B) {
	for _, size := range []struct {
		name  string
		bytes int
	}{{"64KiB", 64 << 10}, {"900KiB", 900 << 10}} {
		lines := goSource(size.bytes)
		lexer := Detect("main.go", "")
		src := 0
		for _, l := range lines {
			src += len(l) + 1
		}
		b.Run(size.name, func(b *testing.B) {
			var out []string
			for b.Loop() {
				var err error
				if out, err = Highlight(context.Background(), lexer, lines, true); err != nil {
					b.Fatal(err)
				}
			}
			painted := 0
			for _, l := range out {
				painted += len(l)
			}
			b.ReportMetric(float64(painted)/float64(src), "out/src")
		})
	}
}
