// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package highlight applies syntax highlighting to source files with Chroma,
// sharing its color palette with glamour so the file view and rendered README
// code blocks look the same.
package highlight

import (
	"github.com/alecthomas/chroma/v2"
	chromastyles "github.com/alecthomas/chroma/v2/styles"
)

// The palettes below are copied verbatim from glamour's default dark and light
// styles (CodeBlock.Chroma), so highlighted source matches the colors glamour
// paints inside rendered README code blocks.
//
// Source: github.com/charmbracelet/glamour v1.0.0, styles/styles.go
// (DarkStyleConfig / LightStyleConfig). glamour is MIT licensed:
//
//	Copyright (c) 2020-2024 Charmbracelet, Inc.
//	Released under the MIT License.

// Style names registered with Chroma. glamour registers its own palette under
// the single fixed name "charm", and only once per process, so the first
// background rendered wins for every later renderer. Registering our palettes
// under distinct names and pointing glamour at them (CodeBlock.Theme) avoids
// that shared-state bug and keeps the two in sync.
const (
	darkStyleName  = "sshtash-dark"
	lightStyleName = "sshtash-light"
)

// darkEntries is glamour's default dark CodeBlock.Chroma palette.
var darkEntries = chroma.StyleEntries{
	chroma.Text:                "#C4C4C4",
	chroma.Error:               "#F1F1F1 bg:#F05B5B",
	chroma.Comment:             "#676767",
	chroma.CommentPreproc:      "#FF875F",
	chroma.Keyword:             "#00AAFF",
	chroma.KeywordReserved:     "#FF5FD2",
	chroma.KeywordNamespace:    "#FF5F87",
	chroma.KeywordType:         "#6E6ED8",
	chroma.Operator:            "#EF8080",
	chroma.Punctuation:         "#E8E8A8",
	chroma.Name:                "#C4C4C4",
	chroma.NameBuiltin:         "#FF8EC7",
	chroma.NameTag:             "#B083EA",
	chroma.NameAttribute:       "#7A7AE6",
	chroma.NameClass:           "#F1F1F1 underline bold",
	chroma.NameDecorator:       "#FFFF87",
	chroma.NameFunction:        "#00D787",
	chroma.LiteralNumber:       "#6EEFC0",
	chroma.LiteralString:       "#C69669",
	chroma.LiteralStringEscape: "#AFFFD7",
	chroma.GenericDeleted:      "#FD5B5B",
	chroma.GenericEmph:         "italic",
	chroma.GenericInserted:     "#00D787",
	chroma.GenericStrong:       "bold",
	chroma.GenericSubheading:   "#777777",
	chroma.Background:          "bg:#373737",
}

// lightEntries is glamour's default light CodeBlock.Chroma palette.
var lightEntries = chroma.StyleEntries{
	chroma.Text:                "#2A2A2A",
	chroma.Error:               "#F1F1F1 bg:#FF5555",
	chroma.Comment:             "#8D8D8D",
	chroma.CommentPreproc:      "#FF875F",
	chroma.Keyword:             "#279EFC",
	chroma.KeywordReserved:     "#FF5FD2",
	chroma.KeywordNamespace:    "#FB406F",
	chroma.KeywordType:         "#7049C2",
	chroma.Operator:            "#FF2626",
	chroma.Punctuation:         "#FA7878",
	chroma.NameBuiltin:         "#0A1BB1",
	chroma.NameTag:             "#581290",
	chroma.NameAttribute:       "#8362CB",
	chroma.NameClass:           "#212121 underline bold",
	chroma.NameConstant:        "#581290",
	chroma.NameDecorator:       "#A3A322",
	chroma.NameFunction:        "#019F57",
	chroma.LiteralNumber:       "#22CCAE",
	chroma.LiteralString:       "#7E5B38",
	chroma.LiteralStringEscape: "#00AEAE",
	chroma.GenericDeleted:      "#FD5B5B",
	chroma.GenericEmph:         "italic",
	chroma.GenericInserted:     "#00D787",
	chroma.GenericStrong:       "bold",
	chroma.GenericSubheading:   "#777777",
	chroma.Background:          "bg:#373737",
}

var (
	darkStyle  = chroma.MustNewStyle(darkStyleName, darkEntries)
	lightStyle = chroma.MustNewStyle(lightStyleName, lightEntries)
)

func init() {
	// Register once at startup, before any concurrent rendering, so glamour
	// can resolve the theme by name and so the styles are available to our
	// own renderer. Registration overwrites by name, but each runs only here.
	chromastyles.Register(darkStyle)
	chromastyles.Register(lightStyle)
}

// StyleName is the registered Chroma style for the background, to pass to
// glamour as CodeBlock.Theme.
func StyleName(dark bool) string {
	if dark {
		return darkStyleName
	}
	return lightStyleName
}

// Style is the Chroma style for the background.
func Style(dark bool) *chroma.Style {
	if dark {
		return darkStyle
	}
	return lightStyle
}
