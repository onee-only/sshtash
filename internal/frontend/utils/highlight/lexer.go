// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package highlight

import (
	"path"
	"strings"

	"github.com/alecthomas/chroma/v2"
	"github.com/alecthomas/chroma/v2/lexers"
)

// noLexer is the set of filenames that Chroma matches to the wrong lexer by
// extension, so we highlight them as plain text instead. go.mod and go.work
// match Modula-2 (*.mod); go.sum has no meaningful lexer.
var noLexer = map[string]bool{
	"go.mod":  true,
	"go.work": true,
	"go.sum":  true,
}

// Detect picks the Chroma lexer for a file by its name, falling back to a
// shebang-based guess when the name is unknown. It returns nil when no useful
// lexer applies, in which case the file is shown as plain text.
func Detect(p, text string) chroma.Lexer {
	base := path.Base(p)
	if noLexer[base] {
		return nil
	}

	l := lexers.Match(base)
	if l == nil && strings.HasPrefix(text, "#!") {
		// Only guess from content for scripts with a shebang line; guessing
		// from arbitrary content misfires too often.
		l = lexers.Analyse(firstLine(text))
	}
	if l == nil {
		return nil
	}
	if l.Config().Name == "plaintext" {
		return nil
	}
	return l
}

// firstLine returns text up to and including its first newline, enough for a
// shebang analysis without scanning a whole file.
func firstLine(text string) string {
	if i := strings.IndexByte(text, '\n'); i >= 0 {
		return text[:i+1]
	}
	return text
}
