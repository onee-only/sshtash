// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"context"
	"errors"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/charmbracelet/x/ansi"
)

// MaxLineBytes is the longest line highlighted: text with a longer line, as
// text larger than Highlight is given, is left plain (ErrTooLarge). Chroma's
// lexers are regular expressions, some of which take time out of all
// proportion on long runs of the same text (a minified bundle, a line of
// dashes), and a match under way cannot be stopped.
const MaxLineBytes = 4 << 10

// ErrTooLarge is returned by Highlight for text it leaves plain for its
// size (see MaxLineBytes).
var ErrTooLarge = errors.New("highlight: too large to highlight")

// Highlight paints lines with the lexer's tokens in the palette for the
// background, returning exactly one string per line. It drives the lexer's
// lazy iterator itself and paints as the tokens arrive, never holding the
// whole token stream, and checks ctx so a highlight left behind when the user
// moves to another file can be cancelled (Chroma has no context support of its
// own). A line whose tokens do not spell out its text is returned plain. An
// error means the caller should keep the plain text.
//
// Text over maxBytes (if positive), or with a line over MaxLineBytes, is
// ErrTooLarge, without being lexed. ctx is checked between tokens: a single
// one may take as long as Chroma takes to match it.
func Highlight(ctx context.Context, lexer chroma.Lexer, lines []string, dark bool, maxBytes int64) ([]string, error) {
	size := 0
	for _, l := range lines {
		if len(l) > MaxLineBytes {
			return nil, ErrTooLarge
		}
		size += len(l) + 1
	}
	if maxBytes > 0 && int64(size) > maxBytes {
		return nil, ErrTooLarge
	}
	// Not EnsureLF, chroma's default, which makes a lone CR a newline: the
	// tokens would run a line ahead of the painter from there.
	it, err := chroma.Coalesce(lexer).Tokenise(&chroma.TokeniseOptions{State: "root"}, strings.Join(lines, "\n"))
	if err != nil {
		return nil, err
	}
	p := painter{
		theme: themeFor(dark),
		lines: lines,
		out:   make([]string, 0, len(lines)),
	}
	for t := it(); t != chroma.EOF && !p.done(); t = it() {
		if err := ctx.Err(); err != nil {
			return nil, err
		}
		p.token(t)
	}
	return p.finish(), nil
}

// painter turns a token stream into painted lines, one source line at a time.
type painter struct {
	theme *theme
	lines []string // the source lines
	out   []string // the painted lines so far

	line int             // the line being painted
	pos  int             // how many bytes of it the tokens have covered
	bad  bool            // the tokens stopped matching the line's text
	b    strings.Builder // the painted line so far
	cur  sgr             // the style the painted line is in
}

// done reports whether every line is painted, so the rest of the stream (a
// lexer's added final newline) can be ignored.
func (p *painter) done() bool { return p.line >= len(p.lines) }

// token paints a token, which may run over several lines.
func (p *painter) token(t chroma.Token) {
	st := p.theme.style(t.Type)
	text := t.Value
	for !p.done() {
		seg, rest, newline := strings.Cut(text, "\n")
		p.segment(st, seg)
		if !newline {
			return
		}
		p.endLine()
		text = rest
	}
}

// segment paints text, the part of a token on the current line, in st.
// Whitespace keeps the current style, since only an underline would show on
// it, so a run of tokens split by spaces shares one escape sequence. Moving
// from a style with only a color to one with a color needs no reset, since
// the new color replaces the old.
func (p *painter) segment(st sgr, text string) {
	if text == "" || p.bad {
		return
	}
	if !strings.HasPrefix(p.lines[p.line][p.pos:], text) {
		p.bad = true
		return
	}
	p.pos += len(text)

	blank := strings.Trim(text, " \t") == ""
	switch {
	case st.open == p.cur.open:
	case blank && !st.underline && !p.cur.underline:
	case st.open == "":
		p.b.WriteString(ansi.ResetStyle)
		p.cur = st
	case !p.cur.attrs && (st.colored || p.cur.open == ""):
		p.b.WriteString(st.open)
		p.cur = st
	default:
		p.b.WriteString(st.sw)
		p.cur = st
	}
	p.b.WriteString(text)
}

// endLine finishes the current line: painted, or plain if its tokens did not
// cover exactly its text.
func (p *painter) endLine() {
	src := p.lines[p.line]
	switch {
	case p.bad || p.pos != len(src):
		p.out = append(p.out, src)
	case p.cur.open != "":
		p.b.WriteString(ansi.ResetStyle)
		fallthrough
	default:
		p.out = append(p.out, p.b.String())
	}
	p.b.Reset()
	p.line, p.pos, p.bad, p.cur = p.line+1, 0, false, sgr{}
}

// finish ends the last line and any the stream fell short of, which are
// returned plain.
func (p *painter) finish() []string {
	for !p.done() {
		p.endLine()
	}
	return p.out
}
