// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync/atomic"
	"testing"

	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
	"github.com/charmbracelet/glamour"
	"github.com/charmbracelet/glamour/styles"
	"github.com/charmbracelet/x/ansi"
)

func TestDetect(t *testing.T) {
	cases := []struct {
		name, path, text, lexer string
	}{
		{"go source", "main.go", "package main\n", "Go"},
		{"makefile", "Makefile", "all:\n\techo hi\n", "Makefile"},
		{"go.mod is plain", "go.mod", "module x\n", ""},
		{"go.sum is plain", "go.sum", "x v1 h1:y\n", ""},
		{"license is plain", "LICENSE", "MIT\n", ""},
		{"shebang script", "run", "#!/bin/sh\necho hi\n", "Bash"},
		{"no ext no shebang", "notes", "just some words\n", ""},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			l := Detect(c.path, c.text)
			got := ""
			if l != nil {
				got = l.Config().Name
			}
			if got != c.lexer {
				t.Fatalf("Detect(%q) lexer = %q, want %q", c.path, got, c.lexer)
			}
		})
	}
}

// paint runs tokens through a painter over lines with theme t.
func paint(t *theme, lines []string, tokens ...chroma.Token) []string {
	p := painter{theme: t, lines: lines}
	for _, tok := range tokens {
		if p.done() {
			break
		}
		p.token(tok)
	}
	return p.finish()
}

func tok(tt chroma.TokenType, v string) chroma.Token { return chroma.Token{Type: tt, Value: v} }

// testTheme colors keywords <K> and names <N>, colors and underlines builtins
// <U>, and emboldens strong text <B> without a color; <0…> is the switch that
// resets first, and text stays plain.
var testTheme = &theme{styles: map[chroma.TokenType]sgr{
	chroma.Keyword:       {open: "<K>", sw: "<0K>", colored: true},
	chroma.Name:          {open: "<N>", sw: "<0N>", colored: true},
	chroma.NameBuiltin:   {open: "<U>", sw: "<0U>", colored: true, attrs: true, underline: true},
	chroma.GenericStrong: {open: "<B>", sw: "<0B>", attrs: true},
	chroma.Text:          {},
}}

// TestPainterEscapes pins down when the painter switches styles: once per run
// of the same style, not around whitespace (unless an underline would show),
// with a reset only when the old style's attributes or color must go, and
// back to plain with a reset.
func TestPainterEscapes(t *testing.T) {
	const reset = "\x1b[m"
	cases := []struct {
		name   string
		tokens []chroma.Token
		want   string
	}{
		{"one run", []chroma.Token{tok(chroma.Keyword, "if"), tok(chroma.Keyword, "x")}, "<K>ifx" + reset},
		{"spaces keep the style", []chroma.Token{
			tok(chroma.Keyword, "if"), tok(chroma.Text, " "), tok(chroma.Name, "x"),
			tok(chroma.Text, "  "), tok(chroma.Name, "y"), tok(chroma.Keyword, "z"),
		}, "<K>if <N>x  y<K>z" + reset},
		{"tabs keep the style", []chroma.Token{tok(chroma.Text, "\t"), tok(chroma.Name, "x"), tok(chroma.Text, "\t"), tok(chroma.Name, "y")}, "\t<N>x\ty" + reset},
		{"plain text resets", []chroma.Token{tok(chroma.Name, "x"), tok(chroma.Text, "+1")}, "<N>x" + reset + "+1"},
		{"leading plain", []chroma.Token{tok(chroma.Text, "("), tok(chroma.Name, "x")}, "(<N>x" + reset},
		{"all plain", []chroma.Token{tok(chroma.Text, "a b")}, "a b"},
		{"space after an underline", []chroma.Token{tok(chroma.NameBuiltin, "u"), tok(chroma.Text, " "), tok(chroma.Name, "x")}, "<U>u" + reset + " <N>x" + reset},
		{"underlined space", []chroma.Token{tok(chroma.Name, "x"), tok(chroma.NameBuiltin, " ")}, "<N>x<U> " + reset},
		{"attributes are reset", []chroma.Token{tok(chroma.NameBuiltin, "u"), tok(chroma.Name, "x")}, "<U>u<0N>x" + reset},
		{"a color is reset", []chroma.Token{tok(chroma.Name, "x"), tok(chroma.GenericStrong, "b")}, "<N>x<0B>b" + reset},
	}
	for _, c := range cases {
		line := ansi.Strip(strings.NewReplacer("<K>", "", "<0K>", "", "<N>", "", "<0N>", "", "<U>", "", "<0U>", "", "<B>", "", "<0B>", "").Replace(c.want))
		if got := paint(testTheme, []string{line}, c.tokens...); len(got) != 1 || got[0] != c.want {
			t.Errorf("%s: got %q, want %q", c.name, got, c.want)
		}
	}
}

// TestPainterLines checks the painted lines always line up with the source:
// a lexer's surplus final line is dropped, lines the stream falls short of and
// lines whose tokens do not spell out their text come back plain.
func TestPainterLines(t *testing.T) {
	lines := []string{"if", "x", ""}
	got := paint(testTheme, lines, tok(chroma.Keyword, "if\n"), tok(chroma.Name, "x\n"), tok(chroma.Text, "\n"), tok(chroma.Name, "extra"))
	want := []string{"<K>if\x1b[m", "<N>x\x1b[m", ""}
	if strings.Join(got, "|") != strings.Join(want, "|") {
		t.Errorf("surplus: got %q, want %q", got, want)
	}

	if got := paint(testTheme, []string{"if", "x"}, tok(chroma.Keyword, "if")); got[0] != "<K>if\x1b[m" || got[1] != "x" {
		t.Errorf("shortfall: got %q, want the second line plain", got)
	}

	// The token does not match the text: the line is kept plain.
	if got := paint(testTheme, []string{"if x", "y"}, tok(chroma.Keyword, "if"), tok(chroma.Name, " z\n"), tok(chroma.Name, "y")); got[0] != "if x" || got[1] != "<N>y\x1b[m" {
		t.Errorf("mismatch: got %q, want the first line plain", got)
	}
	// A line the tokens cover only in part is kept plain too.
	if got := paint(testTheme, []string{"if x"}, tok(chroma.Keyword, "if")); got[0] != "if x" {
		t.Errorf("partial: got %q, want plain", got)
	}
}

func TestHighlightLineCount(t *testing.T) {
	lines := []string{
		"package main",
		"",
		"/* a long",
		"block comment",
		"spanning lines */",
		"func main() {}",
	}
	got, err := Highlight(context.Background(), Detect("main.go", ""), lines, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != len(lines) {
		t.Fatalf("got %d lines, want %d", len(got), len(lines))
	}
}

func TestHighlightPreservesText(t *testing.T) {
	lines := []string{
		"package main",
		"",
		`var s = "hello world"`,
		"// trailing comment",
		"func main() { println(s) }",
		"\tx := 1 // tabs are expanded before highlighting, but keep any",
	}
	got, err := Highlight(context.Background(), Detect("main.go", ""), lines, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range lines {
		if plain := ansi.Strip(got[i]); plain != lines[i] {
			t.Fatalf("line %d text = %q, want %q", i, plain, lines[i])
		}
		if lines[i] != "" && !strings.Contains(got[i], "\x1b[") {
			t.Errorf("line %d is not styled: %q", i, got[i])
		}
	}
}

// TestHighlightLoneCR checks a carriage return within a line is the line's,
// not a newline: the lines after it are highlighted still.
func TestHighlightLoneCR(t *testing.T) {
	lines := []string{
		"x := 1 // a\rb",
		"y := 2",
		"z := 3",
	}
	got, err := Highlight(context.Background(), Detect("main.go", ""), lines, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	for i := range lines {
		if !strings.Contains(got[i], "\x1b[") {
			t.Errorf("line %d is not styled: %q", i, got[i])
		}
	}
}

func TestHighlightColorsMultilineComment(t *testing.T) {
	got, err := Highlight(context.Background(), Detect("main.go", ""), []string{"/* line one", "line two */"}, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	// Both lines of the block comment must carry color, including the second,
	// which would be bare if color did not re-open per line.
	for i, l := range got {
		if !strings.Contains(l, "\x1b[") || !strings.HasSuffix(l, "\x1b[m") {
			t.Fatalf("comment line %d is not styled and closed: %q", i, l)
		}
	}
}

func TestThemesDiffer(t *testing.T) {
	lines := []string{"func main() {}"}
	dark, err := Highlight(context.Background(), Detect("main.go", ""), lines, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	light, err := Highlight(context.Background(), Detect("main.go", ""), lines, false, 0)
	if err != nil {
		t.Fatal(err)
	}
	if dark[0] == light[0] {
		t.Fatal("dark and light render identically")
	}
}

func TestNoBackground(t *testing.T) {
	out, err := Highlight(context.Background(), Detect("main.go", ""), []string{"func main() {}"}, true, 0)
	if err != nil {
		t.Fatal(err)
	}
	// No background SGR codes (48;...) should appear in the file view.
	if strings.Contains(out[0], "48;") {
		t.Fatalf("highlighted source has a background color: %q", out[0])
	}
}

// TestThemeColors checks a token is painted with the palette's color.
func TestThemeColors(t *testing.T) {
	c := Style(true).Get(chroma.Keyword).Colour
	want := fmt.Sprintf("38;2;%d;%d;%d", c.Red(), c.Green(), c.Blue())
	if got := themeFor(true).style(chroma.Keyword).open; !strings.Contains(got, want) {
		t.Errorf("keyword style %q lacks %s", got, want)
	}
	// An unknown subtype resolves through its parent.
	if themeFor(true).style(chroma.Keyword+77) != themeFor(true).style(chroma.Keyword) {
		t.Error("unknown keyword subtype does not take Keyword's style")
	}
}

func TestHighlightCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	big := make([]string, 5000)
	for i := range big {
		big[i] = "func f() { x := 1 + 2 } // comment"
	}
	if _, err := Highlight(ctx, Detect("main.go", ""), big, true, 0); !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestHighlightTooLarge checks text over the limits is left plain, without
// being lexed; and that text under them that some lexers take seconds over
// stops soon once it is no longer wanted.
func TestHighlightTooLarge(t *testing.T) {
	const maxBytes = 256 << 10
	lexer := Detect("main.go", "")
	for name, lines := range map[string][]string{
		"a long line":  {"x := 1", strings.Repeat("a", MaxLineBytes+1)},
		"a large file": slices.Repeat([]string{strings.Repeat("a", 1000)}, maxBytes/1000+1),
	} {
		if _, err := Highlight(context.Background(), lexer, lines, true, maxBytes); !errors.Is(err, ErrTooLarge) {
			t.Errorf("%s: %v, want ErrTooLarge", name, err)
		}
	}
	// What lexers take long over is stopped between its tokens: there are
	// many, each of a line at most.
	under := maxBytes/MaxLineBytes - 1
	for path, line := range map[string]string{
		"s.sql": strings.Repeat("--", MaxLineBytes/2),
		"z.md":  strings.Repeat("*", MaxLineBytes),
		"w.py":  `"""` + strings.Repeat(`x"`, MaxLineBytes/2-2),
	} {
		ctx := &countdown{Context: context.Background()}
		ctx.left.Store(int64(under / 2))
		if _, err := Highlight(ctx, Detect(path, ""), slices.Repeat([]string{line}, under), true, maxBytes); !errors.Is(err, context.Canceled) {
			t.Errorf("%s: %v, want it stopped as its context was, %d tokens in", path, err, under/2)
		}
	}
}

// countdown is a context cancelled once asked its Err left times.
type countdown struct {
	context.Context
	left atomic.Int64
}

func (c *countdown) Err() error {
	if c.left.Add(-1) < 0 {
		return context.Canceled
	}
	return nil
}

// TestPaletteMatchesGlamour guards the copied palette against drift: a few
// token colors must equal glamour's default styles. If glamour changes its
// palette and we bump it, this flags that the copy needs updating.
func TestPaletteMatchesGlamour(t *testing.T) {
	cases := []struct {
		dark bool
		cfg  func() *string
		tt   chroma.TokenType
	}{
		{true, func() *string { return styles.DarkStyleConfig.CodeBlock.Chroma.Keyword.Color }, chroma.Keyword},
		{true, func() *string { return styles.DarkStyleConfig.CodeBlock.Chroma.Comment.Color }, chroma.Comment},
		{false, func() *string { return styles.LightStyleConfig.CodeBlock.Chroma.Keyword.Color }, chroma.Keyword},
		{false, func() *string { return styles.LightStyleConfig.CodeBlock.Chroma.Comment.Color }, chroma.Comment},
	}
	for _, c := range cases {
		want := strings.ToLower(*c.cfg())
		got := strings.ToLower(Style(c.dark).Get(c.tt).Colour.String())
		if got != want {
			t.Fatalf("dark=%v %v color = %s, want %s", c.dark, c.tt, got, want)
		}
	}
}

// TestRegisteredForGlamour checks our styles are registered under distinct
// names so glamour can resolve them as CodeBlock.Theme.
func TestRegisteredForGlamour(t *testing.T) {
	for _, dark := range []bool{true, false} {
		name := StyleName(dark)
		if chromastyles.Get(name).Name != name {
			t.Fatalf("style %q not registered with chroma", name)
		}
	}
}

// glamourCodeLine renders a Markdown code block through glamour pointed at our
// named palette (the way the detail screen does) and returns the colored code
// line.
func glamourCodeLine(t *testing.T, dark bool) string {
	t.Helper()
	cfg := styles.LightStyleConfig
	if dark {
		cfg = styles.DarkStyleConfig
	}
	cfg.CodeBlock.Chroma = nil
	cfg.CodeBlock.Theme = StyleName(dark)
	r, err := glamour.NewTermRenderer(
		glamour.WithStyles(cfg),
		glamour.WithColorProfile(2), // TrueColor, so the Chroma palette is used
		glamour.WithWordWrap(80),
	)
	if err != nil {
		t.Fatal(err)
	}
	out, err := r.Render("```go\nfunc main() {}\n```\n")
	if err != nil {
		t.Fatal(err)
	}
	for _, l := range strings.Split(out, "\n") {
		if strings.Contains(ansi.Strip(l), "func main") {
			return l
		}
	}
	t.Fatal("code line not found in rendered output")
	return ""
}

// TestGlamourPaletteNotPinned guards against glamour's process-global "charm"
// bug: because we point glamour at our own named palettes instead of letting it
// register "charm" once, a dark render followed by a light render must produce
// different code-block colors. Rendering dark first pins "charm" to dark, which
// is exactly the case the bug would break.
func TestGlamourPaletteNotPinned(t *testing.T) {
	dark := glamourCodeLine(t, true)
	light := glamourCodeLine(t, false)
	if dark == light {
		t.Fatal("dark and light code blocks render identically; palette is pinned")
	}
	if _, ok := chromastyles.Registry["charm"]; ok {
		// glamour should never have registered "charm" since Chroma was nil.
		t.Error("glamour registered the shared \"charm\" style")
	}
}

// TestToSGR checks how a palette entry becomes escape sequences: a color, the
// attributes that need a reset to undo, and nothing at all for plain text.
func TestToSGR(t *testing.T) {
	red := chroma.MustParseColour("#ff0000")
	cases := []struct {
		name  string
		entry chroma.StyleEntry
		want  sgr
	}{
		{"plain", chroma.StyleEntry{}, sgr{}},
		{"color", chroma.StyleEntry{Colour: red}, sgr{open: "\x1b[38;2;255;0;0m", sw: "\x1b[0;38;2;255;0;0m", colored: true}},
		{"bold", chroma.StyleEntry{Bold: chroma.Yes}, sgr{open: "\x1b[1m", sw: "\x1b[0;1m", attrs: true}},
		{"underlined color", chroma.StyleEntry{Colour: red, Underline: chroma.Yes}, sgr{
			open: "\x1b[38;2;255;0;0;4m", sw: "\x1b[0;38;2;255;0;0;4m", colored: true, attrs: true, underline: true,
		}},
		{"italic", chroma.StyleEntry{Italic: chroma.Yes}, sgr{open: "\x1b[3m", sw: "\x1b[0;3m", attrs: true}},
	}
	for _, c := range cases {
		if got := toSGR(c.entry); got != c.want {
			t.Errorf("%s: got %+v, want %+v", c.name, got, c.want)
		}
	}
}
