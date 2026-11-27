// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package markdown

import (
	"strings"
	"sync"
	"testing"

	"github.com/charmbracelet/x/ansi"
)

// TestRender checks Markdown is rendered, wrapped to the width, with no
// trailing blank line.
func TestRender(t *testing.T) {
	out, err := Render("# Title\n\nSome *emphasis* and a sentence long enough to wrap at twenty columns.\n", 20, true)
	if err != nil {
		t.Fatal(err)
	}
	plain := ansi.Strip(out)
	if strings.Contains(plain, "*emphasis*") || !strings.Contains(plain, "emphasis") || strings.HasSuffix(out, "\n") {
		t.Errorf("rendered %q", plain)
	}
	for _, l := range strings.Split(plain, "\n") {
		if w := ansi.StringWidth(strings.TrimRight(l, " ")); w > 20 {
			t.Errorf("line %q is %d columns, want at most 20", l, w)
		}
	}
	light, _ := Render("# Title\n\n`code`\n", 40, false)
	dark, _ := Render("# Title\n\n`code`\n", 40, true)
	if light == dark || ansi.Strip(light) != ansi.Strip(dark) {
		t.Error("the backgrounds are not styled apart, or render different text")
	}
	if Width(1) != 1 || Width(80) != 78 {
		t.Errorf("Width(1), Width(80) = %d, %d", Width(1), Width(80))
	}
}

// TestRendersConcurrently runs renders side by side; run with -race.
func TestRendersConcurrently(t *testing.T) {
	var wg sync.WaitGroup
	for i := range 4 {
		wg.Go(func() {
			out, err := Render("# Title\n\n```go\nfunc main() {}\n```\n", 40+i, i%2 == 0)
			if err != nil || !strings.Contains(ansi.Strip(out), "func main") {
				t.Errorf("render: %v %q", err, out)
			}
		})
	}
	wg.Wait()
}
