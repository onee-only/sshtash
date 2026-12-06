// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package find finds text in the lines of a file and paints the matches on
// the lines as shown.
//
// A query is matched literally on each line on its own, so a match never
// spans lines, ignoring case unless it has an upper-case letter. Matches are
// measured in display cells.
package find

import (
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"

	"charm.land/lipgloss/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/text"
)

// Limit caps how many matches are kept, so a query matching nearly
// everything does not paint the whole file.
const Limit = 10000

// Hit is one match: its line and the cells [Col, End) it covers there.
type Hit struct {
	Line, Col, End int
}

// Hits finds q in every line, in order, at most Limit of them. It
// reports whether there were more. Case is ignored unless q has an
// upper-case letter. Matches do not overlap.
func Hits(lines []string, q string) ([]Hit, bool) {
	fold := !strings.ContainsFunc(q, unicode.IsUpper)
	var hits []Hit
	for i, l := range lines {
		ascii := printableASCII(l)
		// The cells up to measured, for a line that is not ASCII: each match
		// is measured from the one before, so a long line is measured once,
		// not again for every match.
		measured, cells := 0, 0
		for off := 0; off < len(l); {
			start, end := indexIn(l[off:], q, fold)
			if start < 0 {
				break
			}
			start, end = start+off, end+off
			col, w := start, end-start // a byte is a cell
			if !ascii {
				cells += ansi.StringWidth(l[measured:start])
				w = ansi.StringWidth(l[start:end])
				col, measured = cells, end
				cells += w
			}
			if w > 0 {
				if len(hits) == Limit {
					return hits, true
				}
				hits = append(hits, Hit{
					Line: i,
					Col:  col,
					End:  col + w,
				})
			}
			off = max(end, start+1)
		}
	}
	return hits, false
}

// Painter paints matches on lines: the current match apart from the rest.
type Painter struct {
	hit, current lipgloss.Style
	// The escape sequences that open hit and current, for painting a match
	// without lipgloss (see paintASCII).
	hitOpen, currentOpen string
}

// NewPainter paints matches with hit, and the current one with current.
func NewPainter(hit, current lipgloss.Style) Painter {
	return Painter{
		hit:         hit,
		current:     current,
		hitOpen:     text.SGROpen(hit),
		currentOpen: text.SGROpen(current),
	}
}

// Line paints, on base, the matches of hits that are on line l. base is the
// line as shown (plain, or painted by the highlighter) and plain its text;
// hits are in order, and current is the index among them of the current
// match.
func (p Painter) Line(base, plain string, l int, hits []Hit, current int) string {
	first := sort.Search(len(hits), func(i int) bool { return hits[i].Line >= l })
	last := first
	for last < len(hits) && hits[last].Line == l {
		last++
	}
	if first == last {
		return base
	}
	if printableASCII(plain) {
		if out, ok := p.paintASCII(base, hits, first, last, current); ok {
			return out
		}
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

// paintASCII paints hits first to last on base, a line whose text is
// printable ASCII, so a byte of text is a cell. It is lipgloss.StyleRanges
// made cheap: one walk over the line, instead of measuring it for every
// match. A match is opened after a reset, so no attribute of the text leaks
// into it, and after it the escape sequences seen since the line's last reset
// are replayed, so the text goes on in its own style. It reports false if
// base has an escape sequence other than a style (SGR) one.
func (p Painter) paintASCII(base string, hits []Hit, first, last, current int) (string, bool) {
	var b strings.Builder
	b.Grow(len(base) + (last-first)*(len(p.currentOpen)+16))
	state := 0 // where the escape sequences since the last reset start
	var seqs []string
	cell, hit, in := 0, first, false
	for i := 0; i < len(base); {
		if base[i] == ansi.ESC {
			n := sgrLen(base[i:])
			if n == 0 {
				return "", false
			}
			seq := base[i : i+n]
			if seq == ansi.ResetStyle || seq == "\x1b[0m" {
				state = len(seqs)
			}
			seqs = append(seqs, seq)
			if !in {
				b.WriteString(seq)
			}
			i += n
			continue
		}
		if !in && hit < last && cell == hits[hit].Col {
			open := p.hitOpen
			if hit == current {
				open = p.currentOpen
			}
			b.WriteString(ansi.ResetStyle)
			b.WriteString(open)
			in = true
		}
		b.WriteByte(base[i])
		cell++
		i++
		if in && cell == hits[hit].End {
			b.WriteString(ansi.ResetStyle)
			for _, seq := range seqs[state:] {
				b.WriteString(seq)
			}
			in = false
			hit++
		}
	}
	if in {
		b.WriteString(ansi.ResetStyle)
	}
	return b.String(), true
}

// sgrLen is the length of the SGR sequence ("ESC [ params m") s starts with,
// or 0 if it does not start with one.
func sgrLen(s string) int {
	if len(s) < 3 || s[1] != '[' {
		return 0
	}
	for i := 2; i < len(s); i++ {
		switch c := s[i]; {
		case c == 'm':
			return i + 1
		case c != ';' && c != ':' && (c < '0' || c > '9'):
			return 0
		}
	}
	return 0
}

// printableASCII reports whether s is all printable ASCII: no control
// characters, and every byte one cell wide.
func printableASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] < 0x20 || s[i] > 0x7e {
			return false
		}
	}
	return true
}

// indexIn is the byte range of the first match of q in s, or -1, -1. With
// fold, case is ignored; the match may then differ from q in byte length.
func indexIn(s, q string, fold bool) (int, int) {
	if !fold {
		if i := strings.Index(s, q); i >= 0 {
			return i, i + len(q)
		}
		return -1, -1
	}
	if isASCII(q) {
		lq := strings.ToLower(q)
		for i := 0; i+len(lq) <= len(s); i++ {
			if hasPrefixASCIIFold(s[i:], lq) {
				return i, i + len(lq)
			}
		}
		return -1, -1
	}
	for i := 0; i < len(s); {
		if n, ok := prefixFold(s[i:], q); ok {
			return i, i + n
		}
		_, size := utf8.DecodeRuneInString(s[i:])
		i += size
	}
	return -1, -1
}

// isASCII reports whether s is all ASCII.
func isASCII(s string) bool {
	for i := 0; i < len(s); i++ {
		if s[i] >= utf8.RuneSelf {
			return false
		}
	}
	return true
}

// hasPrefixASCIIFold reports whether s starts with lq (lower-case ASCII),
// ignoring ASCII case.
func hasPrefixASCIIFold(s, lq string) bool {
	for j := 0; j < len(lq); j++ {
		c := s[j]
		if 'A' <= c && c <= 'Z' {
			c += 'a' - 'A'
		}
		if c != lq[j] {
			return false
		}
	}
	return true
}

// prefixFold reports whether s starts with q ignoring case (Unicode simple
// folding), and how many bytes of s that prefix takes.
func prefixFold(s, q string) (int, bool) {
	n := 0
	for _, qr := range q {
		if n >= len(s) {
			return 0, false
		}
		sr, size := utf8.DecodeRuneInString(s[n:])
		if !foldEqual(sr, qr) {
			return 0, false
		}
		n += size
	}
	return n, true
}

// foldEqual reports whether a and b are the same letter up to case.
func foldEqual(a, b rune) bool {
	if a == b {
		return true
	}
	for r := unicode.SimpleFold(a); r != a; r = unicode.SimpleFold(r) {
		if r == b {
			return true
		}
	}
	return false
}
