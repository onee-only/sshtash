// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package index

import (
	"fmt"
	"io"
	"strings"
	"time"

	"charm.land/bubbles/v2/list"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// item adapts a metadata.Repo to the bubbles list.Item interface.
type item struct {
	repo metadata.Repo
	tags []string // shown by the name, each in parentheses
}

// Title implements list.DefaultItem.
func (i item) Title() string { return i.repo.Name }

// Description implements list.DefaultItem.
func (i item) Description() string { return strings.TrimSpace(i.repo.Description) }

// FilterValue implements list.Item. Filtering matches on the repo name.
func (i item) FilterValue() string { return i.repo.Name }

// updatedString is the "upd: <rel> ago" string shown on the right, as of now,
// or "" when the update time is unknown.
func (i item) updatedString(now time.Time) string {
	if i.repo.LastUpdate.IsZero() {
		return ""
	}
	return "upd: " + relTime(now.Sub(i.repo.LastUpdate))
}

// createdString is what is shown, dimmed, next to the title: the tags, as
// "(mirror)", "private" for a private repository, and the "(YYYY-MM-DD)"
// creation date when it is known.
func (i item) createdString() string {
	var parts []string
	for _, t := range i.tags {
		parts = append(parts, "("+t+")")
	}
	if i.repo.Private {
		parts = append(parts, "private")
	}
	if !i.repo.Created.IsZero() {
		parts = append(parts, "("+i.repo.Created.Format("2006-01-02")+")")
	}
	return strings.Join(parts, " ")
}

// relTime renders a duration as a compact relative time such as " 3mo ago" or
// "45m  ago": a right-aligned two-digit count, a left-aligned two-char unit,
// then "ago". Every result is relTimeWidth columns wide, so a column of them
// lines up on both edges, which widget.Ago's, for prose, do not. Durations
// are clamped to 99 of their unit.
func relTime(d time.Duration) string {
	if d < 0 {
		d = 0
	}

	var n int
	var unit string
	switch {
	case d < time.Minute:
		n, unit = int(d/time.Second), "s"
	case d < time.Hour:
		n, unit = int(d/time.Minute), "m"
	case d < 24*time.Hour:
		n, unit = int(d/time.Hour), "h"
	case d < 30*24*time.Hour:
		n, unit = int(d/(24*time.Hour)), "d"
	case d < 365*24*time.Hour:
		n, unit = int(d/(30*24*time.Hour)), "mo"
	default:
		n, unit = int(d/(365*24*time.Hour)), "y"
	}
	if n > 99 {
		n = 99
	}

	return fmt.Sprintf("%2d%-2s ago", n, unit)
}

// relTimeWidth is the display width of a relTime result: a 2-digit count, a
// 2-char unit, a space, and "ago".
const relTimeWidth = 2 + 2 + 1 + 3

// metaWidth is the width reserved for the right-hand update-time column.
const metaWidth = len("upd: ") + relTimeWidth

// descGutter is how much narrower the description's column is than the
// title's, so the description ends to the left of the update time.
const descGutter = 8

// delegate renders items, two lines each. The first holds the title, the
// dimmed "private" mark and creation date next to it, and the last-update time right-aligned in
// the metaWidth column; the second is the dimmed description.
type delegate struct {
	styles styles
	now    func() time.Time // the clock update times are told by
}

func newDelegate(s styles, now func() time.Time) delegate {
	return delegate{
		styles: s,
		now:    now,
	}
}

func (d delegate) Height() int  { return 2 }
func (d delegate) Spacing() int { return 1 }

// Update implements list.ItemDelegate. No per-item key handling yet.
func (d delegate) Update(_ tea.Msg, _ *list.Model) tea.Cmd { return nil }

// Render implements list.ItemDelegate.
func (d delegate) Render(w io.Writer, m list.Model, index int, listItem list.Item) {
	it, ok := listItem.(item)
	if !ok {
		return
	}

	selected := index == m.Index()
	st := d.styles.itemNormal
	if selected {
		st = d.styles.itemSelected
	}

	// Available width inside the item's frame.
	innerWidth := m.Width() - st.base.GetHorizontalFrameSize()
	if innerWidth < 1 {
		innerWidth = 1
	}

	// Reserve a fixed-width right column for the update time when there is
	// room for it alongside the text; otherwise drop it entirely.
	metaW := metaWidth
	if innerWidth-metaW < 10 {
		metaW = 0
	}
	textW := innerWidth - metaW
	if textW < 1 {
		textW = 1
	}

	// Title line: name, then the dimmed creation date. The date is kept whole
	// and only shown when it fits; the name absorbs any truncation.
	name := it.Title()
	created := it.createdString()
	nameW := textW
	if created != "" && textW-lipgloss.Width(created)-1 >= 1 {
		nameW = textW - lipgloss.Width(created) - 1
	} else {
		created = ""
	}
	title := st.title.Render(widget.Truncate(name, nameW))
	if created != "" {
		title += " " + st.created.Render(created)
	}

	desc := it.Description()
	if desc == "" {
		desc = "(no description)"
	}
	descW := textW - descGutter
	if descW < 1 {
		descW = 1
	}

	left := lipgloss.NewStyle().Width(textW).Render(lipgloss.JoinVertical(
		lipgloss.Left,
		title,
		st.desc.Render(widget.Truncate(desc, descW)),
	))

	if metaW == 0 {
		fmt.Fprint(w, st.base.Render(left)) //nolint:errcheck // list writer
		return
	}

	// Right column: the update time on the title line, right-aligned.
	right := lipgloss.JoinVertical(
		lipgloss.Right,
		st.updated.Align(lipgloss.Right).Width(metaW).Render(it.updatedString(d.now())),
		"",
	)

	fmt.Fprint(w, st.base.Render( //nolint:errcheck // list writer
		lipgloss.JoinHorizontal(lipgloss.Top, left, right),
	))
}
