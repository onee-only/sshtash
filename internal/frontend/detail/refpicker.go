// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"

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
// placed on the currently selected ref when present.
func newRefPicker(branches, tags []git.Ref, current string) refPicker {
	refs := make([]git.Ref, 0, len(branches)+len(tags))
	refs = append(refs, branches...)
	refs = append(refs, tags...)

	p := refPicker{refs: refs}
	for i, r := range refs {
		if r.Name == current {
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
	p.cursor += delta
	if p.cursor < 0 {
		p.cursor = 0
	}
	if p.cursor >= len(p.refs) {
		p.cursor = len(p.refs) - 1
	}
	return p
}

// view renders the dropdown box. Group headers ("Branches"/"Tags") are drawn
// before the first ref of each kind so the two namespaces stay visually
// separate even though the cursor treats the list as flat.
func (p refPicker) view(st styles) string {
	if p.empty() {
		return st.picker.Render(st.dim.Render("no branches or tags"))
	}

	var b strings.Builder
	prevKind := git.RefKind(-1)
	for i, r := range p.refs {
		if r.Kind != prevKind {
			if i > 0 {
				b.WriteByte('\n')
			}
			b.WriteString(st.pickerHeader.Render(groupLabel(r.Kind)))
			b.WriteByte('\n')
			prevKind = r.Kind
		}

		row := "  " + r.Name
		if i == p.cursor {
			row = "> " + r.Name
			b.WriteString(st.pickerActive.Render(row))
		} else {
			b.WriteString(st.pickerItem.Render(row))
		}
		b.WriteByte('\n')
	}

	return st.picker.Render(strings.TrimRight(b.String(), "\n"))
}

// groupLabel is the header shown above a kind's refs.
func groupLabel(kind git.RefKind) string {
	if kind == git.RefTag {
		return "Tags"
	}
	return "Branches"
}
