// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"github.com/onee-only/sshtash/internal/git"
)

// refPicker is the dropdown that lists branches and tags for selection. It is a
// plain value type driven by the detail Model: the Model forwards navigation
// keys to move and reads selected() on commit. Branches are listed first, then
// tags, each under a group header; the cursor walks the flat, selectable rows.
type refPicker struct {
	refs   []git.Ref // branches first, then tags (selectable rows, in order)
	cursor int
}

// newRefPicker builds a picker from the branch and tag lists, with the cursor
// placed on the currently selected ref (matched by full name, so a branch and
// a tag sharing a short name are told apart) when present.
func newRefPicker(branches, tags []git.Ref, currentFull string) refPicker {
	refs := make([]git.Ref, 0, len(branches)+len(tags))
	refs = append(refs, branches...)
	refs = append(refs, tags...)

	p := refPicker{refs: refs}
	for i, r := range refs {
		if r.Full == currentFull {
			p.cursor = i
			break
		}
	}
	return p
}

// empty reports whether there is nothing to pick.
func (p refPicker) empty() bool { return len(p.refs) == 0 }

// selected returns the ref under the cursor and whether one exists.
func (p refPicker) selected() (git.Ref, bool) {
	if p.cursor < 0 || p.cursor >= len(p.refs) {
		return git.Ref{}, false
	}
	return p.refs[p.cursor], true
}

// move shifts the cursor by delta, clamped to the list bounds.
func (p refPicker) move(delta int) refPicker {
	p.cursor = max(min(p.cursor+delta, len(p.refs)-1), 0)
	return p
}

// lines renders the dropdown's rows (without its border) and returns the line
// index of the cursor row. Group headers ("Branches"/"Tags") are drawn before
// the first ref of each kind, with a blank line between groups, so the two
// namespaces stay visually separate even though the cursor treats the list as
// flat.
func (p refPicker) lines(st styles) (lines []string, cursorLine int) {
	prevKind := git.RefKind(-1)
	for i, r := range p.refs {
		if r.Kind != prevKind {
			if i > 0 {
				lines = append(lines, "")
			}
			lines = append(lines, st.pickerHeader.Render(groupLabel(r.Kind)))
			prevKind = r.Kind
		}

		name := r.Name
		if i == p.cursor {
			cursorLine = len(lines)
			lines = append(lines, st.pickerActive.Render("> "+name))
		} else {
			lines = append(lines, st.pickerItem.Render("  "+name))
		}
	}
	return lines, cursorLine
}

// groupLabel is the header shown above a kind's refs.
func groupLabel(kind git.RefKind) string {
	if kind == git.RefTag {
		return "Tags"
	}
	return "Branches"
}
