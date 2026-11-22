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

	"github.com/onee-only/sshtash/internal/metadata"
)

// item adapts a metadata.Repo to the bubbles list.Item interface. The design
// mirrors soft-serve's selection.Item: a title and a one-line description on
// the left, with the last-update and creation times stacked on the right.
type item struct {
	repo metadata.Repo
}

// Title implements list.DefaultItem.
func (i item) Title() string { return i.repo.Name }

// Description implements list.DefaultItem.
func (i item) Description() string { return strings.TrimSpace(i.repo.Description) }

// FilterValue implements list.Item. Filtering matches on the repo name.
func (i item) FilterValue() string { return i.repo.Name }

// updatedString is the "upd: <rel> ago" string shown on the right, or "" when
// the update time is unknown. The relative time is fixed-width so every row's
// update column lines up exactly, regardless of the value.
func (i item) updatedString() string {
	if i.repo.LastUpdate.IsZero() {
		return ""
	}
	return "upd: " + relTime(time.Since(i.repo.LastUpdate))
}

// createdString is the "(YYYY-MM-DD)" creation date shown next to the title, or
// "" when the creation time is unknown.
func (i item) createdString() string {
	if i.repo.Created.IsZero() {
		return ""
	}
	return "(" + i.repo.Created.Format("2006-01-02") + ")"
}

// relTime renders a duration as a compact, fixed-width relative time such as
// " 3mo ago" or "45m  ago": a right-aligned two-digit count, a left-aligned
// two-char unit, then "ago". Every result is relTimeWidth columns wide so a
// column of them aligns on both edges. Durations are clamped to 99 of their
// unit.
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

// relTimeWidth is the fixed display width of a relTime result: a 2-digit count,
// a 2-char unit, a space, and "ago".
const relTimeWidth = 2 + 2 + 1 + 3

// metaWidth is the fixed width reserved for the right-hand update-time column,
// wide enough for "upd: " plus a fixed-width relative time, so the column lines
// up on both edges regardless of the value.
const metaWidth = len("upd: ") + relTimeWidth

// descGutter is extra right-hand space the description leaves empty, so it
// wraps/truncates in a narrower column than the title and ends to the left of
// the update time.
const descGutter = 8

// delegate renders items. It is a trimmed-down version of soft-serve's
// ItemDelegate: two lines per item. The first line holds the title, the dimmed
// creation date next to it, and the last-update time right-aligned in a
// fixed-width block so its right edge does not shift as the relative time
// changes; the second line is a single dimmed description line.
type delegate struct {
	styles styles
}

func newDelegate(s styles) delegate { return delegate{styles: s} }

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
	title := st.title.Render(truncate(name, nameW))
	if created != "" {
		title += " " + st.created.Render(created)
	}

	desc := it.Description()
	if desc == "" {
		desc = "(no description)"
	}
	// The description wraps in a narrower column than the title so it ends
	// well to the left of the update time, keeping the right side airy.
	descW := textW - descGutter
	if descW < 1 {
		descW = 1
	}

	left := lipgloss.NewStyle().Width(textW).Render(lipgloss.JoinVertical(
		lipgloss.Left,
		title,
		st.desc.Render(truncate(desc, descW)),
	))

	if metaW == 0 {
		fmt.Fprint(w, st.base.Render(left)) //nolint:errcheck // list writer
		return
	}

	// Right column: the update time on the title line, right-aligned.
	right := lipgloss.JoinVertical(
		lipgloss.Right,
		st.updated.Align(lipgloss.Right).Width(metaW).Render(it.updatedString()),
		"",
	)

	fmt.Fprint(w, st.base.Render( //nolint:errcheck // list writer
		lipgloss.JoinHorizontal(lipgloss.Top, left, right),
	))
}

// truncate shortens s to fit width, appending an ellipsis when cut.
func truncate(s string, width int) string {
	if width <= 0 {
		return ""
	}
	if lipgloss.Width(s) <= width {
		return s
	}
	if width == 1 {
		return "…"
	}
	// Trim rune by rune until it fits (accounts for wide runes).
	runes := []rune(s)
	for len(runes) > 0 && lipgloss.Width(string(runes))+1 > width {
		runes = runes[:len(runes)-1]
	}
	return string(runes) + "…"
}
