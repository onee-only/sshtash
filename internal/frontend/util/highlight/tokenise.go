// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"context"
	"strings"

	"github.com/alecthomas/chroma/v2"
)

// Span is a run of same-styled text within a line.
type Span struct {
	Type chroma.TokenType
	Text string
}

// cancelCheckEvery is how many tokens are consumed between context checks, so
// cancelling a long tokenisation is responsive without checking on every token.
const cancelCheckEvery = 2048

// Tokenise splits the given lines into per-line spans using the lexer, so the
// result has exactly one entry per input line. It drives the lexer's lazy
// iterator itself, checking ctx so a tokenisation left behind when the user
// moves to another file can be cancelled (Chroma has no context support of its
// own). An error means the caller should fall back to plain text.
func Tokenise(ctx context.Context, lexer chroma.Lexer, lines []string) ([][]Span, error) {
	src := strings.Join(lines, "\n")
	it, err := chroma.Coalesce(lexer).Tokenise(nil, src)
	if err != nil {
		return nil, err
	}

	var tokens []chroma.Token
	for i, t := 0, it(); t != chroma.EOF; i, t = i+1, it() {
		if i%cancelCheckEvery == 0 {
			select {
			case <-ctx.Done():
				return nil, ctx.Err()
			default:
			}
		}
		tokens = append(tokens, t)
	}

	return toSpans(chroma.SplitTokensIntoLines(tokens), len(lines)), nil
}

// toSpans converts Chroma's per-line tokens to spans, forcing the result to
// exactly want lines. A lexer configured with EnsureNL appends a trailing
// newline, which yields one extra (empty) line; any such surplus is dropped,
// and a shortfall is padded, so spans and source lines always line up.
func toSpans(lines [][]chroma.Token, want int) [][]Span {
	out := make([][]Span, want)
	for i := 0; i < want; i++ {
		if i >= len(lines) {
			out[i] = nil
			continue
		}
		spans := make([]Span, 0, len(lines[i]))
		for _, t := range lines[i] {
			text := strings.TrimSuffix(t.Value, "\n")
			if text == "" {
				continue
			}
			spans = append(spans, Span{Type: t.Type, Text: text})
		}
		out[i] = spans
	}
	return out
}
