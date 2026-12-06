// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package cursor moves a cursor on a list, and keeps it in view, as every
// list of sshtash's screens does: a plugin tab's lists move as theirs.
package cursor

// Move is where a cursor on a list of n rows, page of which fit, is after
// key: up/k and down/j move it a row, pgup and pgdown a page, ctrl+u and
// ctrl+d half of one, and g/home and G/end to the first row and the last.
// ok is false for any other key, the cursor where it was.
func Move(key string, cursor, n, page int) (_ int, ok bool) {
	page = max(page, 1)
	switch key {
	case "up", "k":
		cursor--
	case "down", "j":
		cursor++
	case "pgup":
		cursor -= page
	case "pgdown":
		cursor += page
	case "ctrl+u":
		cursor -= max(page/2, 1)
	case "ctrl+d":
		cursor += max(page/2, 1)
	case "g", "home":
		cursor = 0
	case "G", "end":
		cursor = n - 1
	default:
		return cursor, false
	}
	return max(min(cursor, n-1), 0), true
}

// Follow returns the scroll offset for a window of height lines over total
// lines, moved as little as possible from offset so that lines start..end are
// visible. A block taller than the window shows its top.
func Follow(offset, start, end, total, height int) int {
	height = max(height, 1)
	end = min(end, start+height-1)
	if start < offset {
		offset = start
	}
	if end >= offset+height {
		offset = end - height + 1
	}
	return max(min(offset, total-height), 0)
}

// Scroll is where a window of page lines over total lines starts after key,
// from offset, for the keys Move takes: up/k and down/j a line, pgup and
// pgdown a page, ctrl+u and ctrl+d half of one, and g/home and G/end to the
// top and the end. ok is false for any other key, the window where it was.
func Scroll(key string, offset, total, page int) (_ int, ok bool) {
	last := max(total-max(page, 1), 0)
	return Move(key, min(offset, last), last+1, page)
}
