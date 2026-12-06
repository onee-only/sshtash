// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mirror

import (
	"fmt"
	"strings"
	"time"

	"github.com/onee-only/sshtash/plugin/text"
	"github.com/onee-only/sshtash/plugin/tui"
)

func (t *tab) hints() []tui.Hint {
	if t.form != nil {
		return t.form.hints()
	}
	if t.confirm {
		return []tui.Hint{tui.Bind("y", "remove"), tui.Bind("any", "keep")}
	}
	hints := []tui.Hint{tui.Bind("↑/↓", "select"), tui.Bind("a", "add push mirror"), tui.Bind("m", "mirror of")}
	if _, _, cred, st, ok := t.selected(); ok {
		hints = append(hints, tui.Bind("s", "sync"), tui.Bind("x", "remove"))
		if st.Unknown != "" {
			hints = append(hints, tui.Bind("t", "trust host"))
		}
		if c, ok := t.m.conf.Credentials[cred]; ok && c.SSHKey != "" {
			hints = append(hints, tui.Bind("p", "copy key"))
		}
	}
	return hints
}

// view draws the tab: as much of it as fits, the selected mirror always
// shown, and the last action's outcome under it.
func (t *tab) view() string {
	th := t.theme
	var b strings.Builder
	line := func(s string) { b.WriteString(s + "\n") }
	if t.loadErr != nil {
		line(th.Delete.Render("Could not read the mirrors: " + t.loadErr.Error()))
	}
	if t.form != nil {
		t.form.view(&b, th)
		return b.String()
	}

	// The lines each row's mirror takes, to keep the selected one shown.
	var spans [][2]int
	lines := func() int { return strings.Count(b.String(), "\n") }
	span := func(draw func()) {
		start := lines()
		draw()
		spans = append(spans, [2]int{start, lines()})
	}
	line(th.Subject.Render("Mirror of"))
	if p := t.ms.Pull; p != nil {
		every := "every " + time.Duration(t.m.conf.Interval).String()
		if p.Interval > 0 {
			every = "every " + time.Duration(p.Interval).String()
		}
		span(func() { t.row(&b, 0, p.URL, p.Credential, every, t.ms.PullState) })
	} else {
		span(func() {
			t.marker(&b, 0)
			line(th.Note.Render("Not a mirror. m makes it a mirror of a remote."))
		})
	}
	line("")
	line(th.Subject.Render("Push mirrors"))
	if len(t.ms.Pushes) == 0 {
		line("  " + th.Note.Render("None. a adds one: the repository is pushed to it as it changes."))
	}
	for i, p := range t.ms.Pushes {
		mode := "mirror"
		if p.Keep {
			mode = "keep divergent"
		}
		span(func() { t.row(&b, i+1, p.URL, p.Credential, mode, t.ms.States[p.ID]) })
	}

	var foot []string
	if t.confirm {
		_, url, _, _, _ := t.selected()
		foot = []string{"", th.Delete.Render("Remove the mirror " + url + "? y removes it; nothing at the remote changes.")}
	} else if t.note != "" {
		foot = []string{"", th.Note.Render(t.note)}
	}
	body := strings.Split(strings.TrimSuffix(b.String(), "\n"), "\n")
	return strings.Join(append(t.window(body, spans[min(t.cursor, len(spans)-1)], len(foot)), foot...), "\n")
}

// window is the lines of body that fit over reserved lines: from the top,
// as far down as the selected lines, sel, need. What is left out is said,
// a line above and below.
func (t *tab) window(body []string, sel [2]int, reserved int) []string {
	room := max(t.height-reserved, 3)
	if t.height <= 0 || len(body) <= room {
		return body
	}
	for off := 0; ; off++ {
		shown := room
		if off > 0 {
			shown-- // "↑ more"
		}
		below := off+shown < len(body)
		if below {
			shown-- // "↓ more"
		}
		if sel[1] > off+shown && off < sel[0] {
			continue
		}
		var out []string
		if off > 0 {
			out = append(out, t.theme.Note.Render(fmt.Sprintf("  ↑ %d more", off)))
		}
		out = append(out, body[off:min(off+shown, len(body))]...)
		if below {
			out = append(out, t.theme.Note.Render(fmt.Sprintf("  ↓ %d more", len(body)-off-shown)))
		}
		return out
	}
}

func (t *tab) marker(b *strings.Builder, row int) {
	if row == t.cursor {
		b.WriteString(t.theme.Cursor.Render(">") + " ")
	} else {
		b.WriteString("  ")
	}
}

// row draws a mirror: its URL, credential and mode, and how it went.
func (t *tab) row(b *strings.Builder, i int, url, cred, mode string, st State) {
	th := t.theme
	t.marker(b, i)
	if cred == "" {
		cred = "no credential"
	}
	parts := []string{url, th.Note.Render(cred)}
	if mode != "" {
		parts = append(parts, th.Note.Render(mode))
	}
	b.WriteString(strings.Join(parts, th.Note.Render(" · ")) + "\n")
	now := t.m.now()
	var status string
	switch {
	case st.LastTry.IsZero():
		status = th.Note.Render("Not synced yet.")
	case st.failing():
		status = th.Delete.Render("Failed " + text.Ago(now, st.LastTry) + ": " + text.FirstLine(st.Err))
		if !st.LastOK.IsZero() {
			status += th.Note.Render(" (last synced " + text.Ago(now, st.LastOK) + ")")
		}
		if !st.NextTry.IsZero() {
			status += th.Note.Render("; tried again " + until(now, st.NextTry))
		}
	default:
		status = th.Add.Render("Synced " + text.Ago(now, st.LastOK))
		if st.Note != "" {
			status += th.Note.Render(": " + st.Note)
		}
	}
	b.WriteString("    " + status + "\n")
	for _, r := range st.Refs {
		if r.Err != "" {
			b.WriteString("    " + th.Delete.Render(r.Name+": "+r.Err) + "\n")
		}
	}
	if p, ok := t.pending[st.Unknown]; ok && st.Unknown != "" {
		b.WriteString("    " + th.Note.Render(fmt.Sprintf("%s offers the key %s: t trusts it, if it is the host's.", p.Host, p.Fingerprint)) + "\n")
	}
}

func until(now, t time.Time) string {
	d := t.Sub(now)
	switch {
	case d <= 0:
		return "now"
	case d < time.Minute:
		return "in under a minute"
	case d < time.Hour:
		return fmt.Sprintf("in %dm", int(d.Minutes()))
	}
	return fmt.Sprintf("in %dh", int(d.Hours()))
}
