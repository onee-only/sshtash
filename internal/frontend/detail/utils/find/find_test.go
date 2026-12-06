// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package find

import (
	"context"
	"slices"
	"strings"
	"testing"

	"charm.land/lipgloss/v2"
	uv "github.com/charmbracelet/ultraviolet"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
	"github.com/onee-only/sshtash/internal/frontend/utils/highlight"
	"github.com/onee-only/sshtash/internal/frontend/utils/palette"
	"github.com/onee-only/sshtash/tests/utils/scaling"
)

func TestHits(t *testing.T) {
	for _, c := range []struct {
		name  string
		lines []string
		q     string
		want  []Hit
	}{
		{"no overlap", []string{"aaaa"}, "aa", []Hit{{0, 0, 2}, {0, 2, 4}}},
		{"each line", []string{"ab", "", "xab"}, "ab", []Hit{{0, 0, 2}, {2, 1, 3}}},
		{"cells, not bytes", []string{"한글 main"}, "main", []Hit{{0, 5, 9}}},
		{"unicode case", []string{"xÄBc"}, "äb", []Hit{{0, 1, 3}}},
		{"ascii case", []string{"Foo FOO foo"}, "foo", []Hit{{0, 0, 3}, {0, 4, 7}, {0, 8, 11}}},
		{"case kept", []string{"Foo FOO foo"}, "FOO", []Hit{{0, 4, 7}}},
		{"unicode query, case kept", []string{"Äb äb"}, "Äb", []Hit{{0, 0, 2}}},
		{"none", []string{"abc"}, "x", nil},
	} {
		got, more := Hits(c.lines, c.q)
		if more || !slices.Equal(got, c.want) {
			t.Errorf("%s: %+v (more %v), want %+v", c.name, got, more, c.want)
		}
	}

	hits, more := Hits([]string{strings.Repeat("x", Limit+5)}, "x")
	if len(hits) != Limit || !more {
		t.Errorf("%d matches, more %v; want the first %d and more", len(hits), more, Limit)
	}
}

// TestHitsLongLine checks matches on a long line that is not ASCII are
// measured as the line from its start would be, and without measuring it
// again for each: the time grows with the line, not its square.
func TestHitsLongLine(t *testing.T) {
	long := func(n int) string { return "é한" + strings.Repeat(strings.Repeat("a", 97)+"x", n) }
	scaling.Linear(t, 200, func(n int) { Hits([]string{long(n)}, "x") })
	line := long(10000)
	hits, _ := Hits([]string{line}, "x")
	if len(hits) != 10000 {
		t.Fatalf("%d hits", len(hits))
	}
	for _, i := range []int{0, 1, 4999, 9999} {
		at := strings.Index(line, strings.Repeat("a", 97)+"x") + i*98 + 97
		want := ansi.StringWidth(line[:at])
		if h := hits[i]; h.Col != want || h.End != want+1 {
			t.Errorf("hit %d at %d–%d, want %d", i, h.Col, h.End, want)
		}
	}
}

func testPainter() Painter {
	return NewPainter(
		lipgloss.NewStyle().Foreground(palette.Bright).Background(palette.Subtle),
		lipgloss.NewStyle().Foreground(palette.Black).Background(palette.Yellow).Bold(true),
	)
}

// TestLine checks the current match is painted apart from the rest, and a
// line without matches is left as it is.
func TestLine(t *testing.T) {
	p := testPainter()
	lines := []string{"main main", "none", "한 main"}
	hits, _ := Hits(lines, "main")
	got := p.Line(lines[0], lines[0], 0, hits, 1)
	if want := p.hit.Render("main") + " " + p.current.Render("main"); ansi.Strip(got) != lines[0] || !slices.Equal(cells(got), cells(want)) {
		t.Errorf("line 0 = %q, want %q", got, want)
	}
	if got := p.Line(lines[1], lines[1], 1, hits, 0); got != lines[1] {
		t.Errorf("a line without matches = %q", got)
	}
	// Not ASCII: painted the general way.
	if got := p.Line(lines[2], lines[2], 2, hits, 2); !slices.Equal(cells(got), cells("한 "+p.current.Render("main"))) {
		t.Errorf("line 2 = %q", got)
	}
}

// TestPaintASCIIMatchesStyleRanges checks the fast painter gives every cell
// the content and style lipgloss.StyleRanges does, on highlighted source with
// bold, italic and colored tokens, matches inside and across tokens, at the
// start and end of lines.
func TestPaintASCIIMatchesStyleRanges(t *testing.T) {
	src := []string{
		"package main",
		"",
		"// Comment about main, in italics.",
		"func main() { return fmt.Sprintf(\"%d main\", 42) }",
		"type T struct{ x, y int } // main",
		"main",
		"    ",
	}
	p := testPainter()
	for _, dark := range []bool{true, false} {
		colored, err := highlight.Highlight(context.Background(), highlight.Detect("x.go", strings.Join(src, "\n")), src, dark, 0)
		if err != nil {
			t.Fatal(err)
		}
		for _, q := range []string{"main", "n", "in", " ", "c", "t s", "() {", "42) }", "x, y"} {
			hits, _ := Hits(src, q)
			for cur := range hits {
				for l, base := range colored {
					first, last := lineHits(hits, l)
					fast, ok := p.paintASCII(base, hits, first, last, cur)
					if !ok {
						t.Fatalf("paintASCII gave up on %q", base)
					}
					slow := p.paintSlow(base, hits, first, last, cur)
					if a, b := cells(fast), cells(slow); !slices.Equal(a, b) {
						t.Errorf("dark %v, %q, current %d, line %d:\nfast %q\nslow %q", dark, q, cur, l, fast, slow)
					}
				}
			}
		}
	}
	// Anything but a style sequence makes it give up.
	hits, _ := Hits([]string{"ab"}, "a")
	if _, ok := p.paintASCII("\x1b]8;;x\x1b\\ab", hits, 0, 1, 0); ok {
		t.Error("paintASCII took a hyperlink")
	}
}

// lineHits is the range of hits on line l.
func lineHits(hits []Hit, l int) (int, int) {
	first := 0
	for first < len(hits) && hits[first].Line < l {
		first++
	}
	last := first
	for last < len(hits) && hits[last].Line == l {
		last++
	}
	return first, last
}

// paintSlow paints hits first to last the general way, with
// lipgloss.StyleRanges.
func (p Painter) paintSlow(base string, hits []Hit, first, last, current int) string {
	if first == last {
		return base
	}
	var ranges []lipgloss.Range
	for i := first; i < last; i++ {
		style := p.hit
		if i == current {
			style = p.current
		}
		ranges = append(ranges, lipgloss.NewRange(hits[i].Col, hits[i].End, style))
	}
	return lipgloss.StyleRanges(base, ranges...)
}

// cell is what a terminal shows in one cell.
type cell struct {
	content string
	style   uv.Style
}

// cells is s as a terminal draws it, cell by cell.
func cells(s string) []cell {
	var out []cell
	for _, line := range uv.NewStyledString(s).Lines(ansi.GraphemeWidth) {
		for _, c := range line {
			out = append(out, cell{c.Content, c.Style})
		}
	}
	return out
}

// BenchmarkHits searches about 900 KiB of source, the size of the largest
// file shown, for a query that matches nowhere (the whole text is read) and
// one that matches on every line (stopping at Limit).
func BenchmarkHits(b *testing.B) {
	const line = "    if x := compute(a, b); x > limit {    // tabs expanded\n"
	lines := text.Lines(strings.Repeat(line, (900<<10)/len(line)))
	for _, c := range []struct{ name, q string }{
		{"none/ascii-fold", "nowhere"},
		{"none/case", "Nowhere"},
		{"none/unicode-fold", "nöwhere"},
		{"every-line", "limit"},
	} {
		b.Run(c.name, func(b *testing.B) {
			for b.Loop() {
				Hits(lines, c.q)
			}
		})
	}
}
