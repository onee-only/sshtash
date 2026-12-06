// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package widget

import (
	"fmt"
	"strings"
	"time"
)

// Ago and FirstLine are how the plugins' tabs say what they show alike:
// how long ago something was, and an error on one line.

// Ago is how long before now t was, roughly: "just now", "5m ago", "3h
// ago", "4d ago", or its date, past two months; "—" for no time.
func Ago(now, t time.Time) string {
	d := now.Sub(t)
	switch {
	case t.IsZero():
		return "—"
	case d < time.Minute:
		return "just now"
	case d < time.Hour:
		return fmt.Sprintf("%dm ago", int(d.Minutes()))
	case d < 48*time.Hour:
		return fmt.Sprintf("%dh ago", int(d.Hours()))
	case d < 60*24*time.Hour:
		return fmt.Sprintf("%dd ago", int(d.Hours()/24))
	}
	return t.Format("2006-01-02")
}

// OneLine is s, pasted text, on one line: the line breaks at its end gone,
// and those within it each a space.
func OneLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// FirstLine is s up to its first line break: an error, say, on one line.
func FirstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return first
}
