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

// pickerRow is one line of the dropdown: a group header, the blank line
// between groups, or the ref at index ref.
type pickerRow struct {
	header string // the group label, for a header row
	ref    int    // index into refs, or -1 for a header or blank row
}

// rows lays the dropdown out (without its border) and returns the row of the
// cursor. Group headers ("Branches"/"Tags") come before the first ref of each
// kind, with a blank line between groups, so the two namespaces stay visually
// separate even though the cursor treats the list as flat.
func (p refPicker) rows() (rows []pickerRow, cursorRow int) {
	prevKind := git.RefKind(-1)
	for i, r := range p.refs {
		if r.Kind != prevKind {
			if i > 0 {
				rows = append(rows, pickerRow{ref: -1})
			}
			rows = append(rows, pickerRow{header: groupLabel(r.Kind), ref: -1})
			prevKind = r.Kind
		}
		if i == p.cursor {
			cursorRow = len(rows)
		}
		rows = append(rows, pickerRow{ref: i})
	}
	return rows, cursorRow
}

// renderRow renders one row of the dropdown.
func (p refPicker) renderRow(st styles, r pickerRow) string {
	switch {
	case r.header != "":
		return st.pickerHeader.Render(r.header)
	case r.ref < 0:
		return ""
	case r.ref == p.cursor:
		return st.pickerActive.Render("> " + p.refs[r.ref].Name)
	default:
		return st.pickerItem.Render("  " + p.refs[r.ref].Name)
	}
}

// groupLabel is the header shown above a kind's refs.
func groupLabel(kind git.RefKind) string {
	if kind == git.RefTag {
		return "Tags"
	}
	return "Branches"
}
