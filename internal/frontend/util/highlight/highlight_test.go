// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"context"
	"strings"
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

// TestToSpansForcesLineCount checks the span count is forced to the source line
// count, dropping a lexer's surplus trailing line and padding a shortfall, so
// spans and source lines always line up.
func TestToSpansForcesLineCount(t *testing.T) {
	tok := func(v string) chroma.Token { return chroma.Token{Type: chroma.Text, Value: v} }

	// Surplus: a lexer with EnsureNL can yield a trailing empty line.
	surplus := [][]chroma.Token{{tok("a")}, {tok("b\n")}, {tok("")}}
	if got := toSpans(surplus, 2); len(got) != 2 {
		t.Errorf("surplus: got %d span lines, want 2", len(got))
	}

	// Shortfall: fewer token lines than source lines are padded with nil.
	short := [][]chroma.Token{{tok("a")}}
	got := toSpans(short, 3)
	if len(got) != 3 {
		t.Fatalf("shortfall: got %d span lines, want 3", len(got))
	}
	if got[1] != nil || got[2] != nil {
		t.Errorf("shortfall: padded lines = %v, want nil", got[1:])
	}

	// A trailing newline on a token is not kept in its span text.
	if got := toSpans([][]chroma.Token{{tok("x\n")}}, 1); len(got[0]) != 1 || got[0][0].Text != "x" {
		t.Errorf("span text = %v, want [x]", got[0])
	}
}

func TestTokeniseLineCount(t *testing.T) {
	lines := []string{
		"package main",
		"",
		"/* a long",
		"block comment",
		"spanning lines */",
		"func main() {}",
	}
	spans, err := Tokenise(context.Background(), Detect("main.go", ""), lines)
	if err != nil {
		t.Fatal(err)
	}
	if len(spans) != len(lines) {
		t.Fatalf("got %d span lines, want %d", len(spans), len(lines))
	}
}

func TestRenderPreservesText(t *testing.T) {
	lines := []string{
		"package main",
		"",
		`var s = "hello world"`,
		"// trailing comment",
		"func main() { println(s) }",
	}
	spans, err := Tokenise(context.Background(), Detect("main.go", ""), lines)
	if err != nil {
		t.Fatal(err)
	}
	got := ThemeFor(true).Render(spans)
	for i := range lines {
		if plain := ansi.Strip(got[i]); plain != lines[i] {
			t.Fatalf("line %d text = %q, want %q", i, plain, lines[i])
		}
	}
}

func TestRenderColorsMultilineComment(t *testing.T) {
	lines := []string{"/* line one", "line two */"}
	spans, err := Tokenise(context.Background(), Detect("main.go", ""), lines)
	if err != nil {
		t.Fatal(err)
	}
	got := ThemeFor(true).Render(spans)
	// Both lines of the block comment must carry color, including the second,
	// which would be bare if color did not re-open per line.
	for i, l := range got {
		if !strings.Contains(l, "\x1b[") {
			t.Fatalf("comment line %d has no styling: %q", i, l)
		}
	}
}

func TestThemesDiffer(t *testing.T) {
	lines := []string{"func main() {}"}
	spans, err := Tokenise(context.Background(), Detect("main.go", ""), lines)
	if err != nil {
		t.Fatal(err)
	}
	dark := ThemeFor(true).Render(spans)[0]
	light := ThemeFor(false).Render(spans)[0]
	if dark == light {
		t.Fatal("dark and light render identically")
	}
}

func TestNoBackground(t *testing.T) {
	lines := []string{"func main() {}"}
	spans, err := Tokenise(context.Background(), Detect("main.go", ""), lines)
	if err != nil {
		t.Fatal(err)
	}
	out := ThemeFor(true).Render(spans)[0]
	// No background SGR codes (48;...) should appear in the file view.
	if strings.Contains(out, "\x1b[48") {
		t.Fatalf("highlighted source has a background color: %q", out)
	}
}

func TestTokeniseCancelled(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	big := make([]string, 50000)
	for i := range big {
		big[i] = "func f() { x := 1 + 2 } // comment"
	}
	if _, err := Tokenise(ctx, Detect("main.go", ""), big); err == nil {
		t.Fatal("expected cancellation error, got nil")
	}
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
