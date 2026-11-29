// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package mail

import (
	"fmt"
	"strings"
	"time"

	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/plugin/mail/internal/api"
)

// view draws the tab: the list, or the thread open.
func (t *tab) view() string {
	var lines []string
	if o := t.open; o != nil {
		if o.diff != nil {
			return o.diff.View()
		}
		lines = t.threadLines()
		room := t.threadRoom()
		lines = lines[min(o.scroll, max(len(lines)-room, 0)):]
		lines = lines[:min(len(lines), room)]
	} else {
		lines = t.listLines()
	}
	switch {
	case t.open != nil && t.open.confirm:
		lines = append(lines, t.theme.Delete.Render(fmt.Sprintf("Mark #%d spam? It is hidden, and what its sender mails from now on. y marks it.", t.open.num)))
	case t.note != "":
		lines = append(lines, t.theme.Note.Render(t.note))
	}
	for i, l := range lines {
		lines[i] = ansi.Truncate(l, max(t.width, 1), "…")
	}
	return strings.Join(lines, "\n")
}

// listLines is the list, as much of it as fits, the cursor's row shown.
func (t *tab) listLines() []string {
	th := t.theme
	var filters []string
	for i, name := range []string{"Open", "Closed", "All"} {
		if i == t.filter {
			filters = append(filters, th.Subject.Render(name))
		} else {
			filters = append(filters, th.Note.Render(name))
		}
	}
	head := strings.Join(filters, th.Note.Render(" · "))
	if addr := t.m.address(t.repo.Name); addr != "" {
		head += th.Note.Render("    mail " + addr + " to open one")
	}
	lines := []string{head, ""}
	items := t.shown()
	switch {
	case !t.listed && t.listErr == nil:
		return append(lines, th.Note.Render("Loading…"))
	case t.listErr != nil:
		return append(lines, th.Delete.Render("sshtash-mail did not answer: "+firstLine(t.listErr.Error())))
	case len(items) == 0:
		what := map[int]string{showOpen: "No open ", showClosed: "No closed ", showAll: "No "}[t.filter]
		kind := "issues"
		if t.kind == api.Patch {
			kind = "patches"
		}
		return append(lines, th.Note.Render(what+kind+"."))
	}
	room := t.listRoom()
	now := time.Now()
	for i := t.scroll; i < min(t.scroll+room, len(items)); i++ {
		lines = append(lines, t.row(items[i], i == t.cursor, now))
	}
	return lines
}

// listHead is how many lines the list has above its rows.
const listHead = 2

// listRoom is how many rows of the list fit, under its head and over the
// note, if there is one.
func (t *tab) listRoom() int {
	room := max(t.height-listHead, 1)
	if t.note != "" {
		room = max(room-1, 1)
	}
	return room
}

// threadRoom is how many lines of the open thread fit, over the note or
// the question, if there is one.
func (t *tab) threadRoom() int {
	room := max(t.height, 1)
	if t.note != "" || t.open.confirm {
		room = max(room-1, 1)
	}
	return room
}

// keepInView scrolls the list to keep the cursor's row in it, moving no
// more than it must, or the open thread to keep within it: in Update, not
// View, which sees a copy of the tab.
func (t *tab) keepInView() {
	if o := t.open; o != nil {
		if o.diff == nil && o.scroll > 0 {
			o.scroll = min(o.scroll, max(len(t.threadLines())-t.threadRoom(), 0))
		}
		return
	}
	room, n := t.listRoom(), len(t.shown())
	t.scroll = min(max(t.scroll, t.cursor-room+1), t.cursor)
	t.scroll = max(min(t.scroll, n-room), 0)
}

// row is a thread, listed.
func (t *tab) row(s api.Summary, selected bool, now time.Time) string {
	th := t.theme
	marker := "  "
	if selected {
		marker = th.Cursor.Render("> ")
	}
	num := th.Hash.Render(fmt.Sprintf("#%-4d", s.Num))
	title := s.Title
	if s.Kind == api.Patch && s.Versions > 1 {
		title = fmt.Sprintf("[v%d] %s", s.Versions, title)
	}
	var tail []string
	tail = append(tail, s.Author.String(), ago(now, s.Updated))
	if s.State == api.Closed {
		tail = append(tail, "closed")
	}
	if s.Kind == api.Patch && s.Patches > 0 {
		tail = append(tail, plural(s.Patches, "patch"))
	}
	if s.Comments > 0 {
		tail = append(tail, plural(s.Comments, "comment"))
	}
	if !s.Verified {
		tail = append(tail, "unverified")
	}
	pre := ""
	if s.Hidden != "" {
		pre = th.Delete.Render("[" + string(s.Hidden) + "] ")
	}
	right := th.Note.Render(strings.Join(tail, " · "))
	if s.Unread {
		right += " " + th.Add.Render("●")
	}
	left := marker + num + " " + pre
	room := t.width - ansi.StringWidth(left) - ansi.StringWidth(right) - 2
	title = ansi.Truncate(title, max(room, 10), "…")
	gap := max(t.width-ansi.StringWidth(left)-ansi.StringWidth(title)-ansi.StringWidth(right), 2)
	return left + th.Subject.Render(title) + strings.Repeat(" ", gap) + right
}

// threadLines is the open thread, all of it.
func (t *tab) threadLines() []string {
	th, o := t.theme, t.open
	switch {
	case o.loading:
		return []string{th.Note.Render("Loading…")}
	case o.err != nil:
		return []string{th.Delete.Render("Could not read #" + fmt.Sprint(o.num) + ": " + firstLine(o.err.Error()))}
	case o.t == nil:
		return nil
	}
	tt := o.t
	now := time.Now()
	lines := []string{th.Hash.Render(fmt.Sprintf("#%d ", tt.Num)) + th.Subject.Render(tt.Title)}
	state := th.Add.Render("open")
	if tt.State == api.Closed {
		state = th.Delete.Render("closed")
	}
	info := state + th.Note.Render(fmt.Sprintf(" · %s · opened %s by %s", tt.Kind, ago(now, tt.Opened), person(tt.Author)))
	if tt.Hidden != "" {
		info += " " + th.Delete.Render("[hidden: "+string(tt.Hidden)+"]")
	}
	lines = append(lines, info, th.Note.Render("Reply by mail: "+tt.Address), "")
	if o.picking {
		return append(lines, t.pickLines()...)
	}
	if t.kind == api.Patch {
		lines = append(lines, t.seriesLines()...)
		lines = append(lines, "")
	}
	if o.raw {
		return append(lines, t.rawLines()...)
	}
	for _, m := range tt.Messages {
		if m.Kind == api.PatchMessage {
			continue // the series shows them
		}
		lines = append(lines, t.messageLines(m, now)...)
	}
	return lines
}

func person(p api.Person) string {
	if p.Name != "" {
		return p.Name + " <" + p.Addr + ">"
	}
	return p.Addr
}

// messageLines is a message: who sent it and when, and its text.
func (t *tab) messageLines(m api.Message, now time.Time) []string {
	th := t.theme
	head := th.Subject.Render(m.From.String()) + th.Note.Render(" · "+ago(now, m.Date))
	switch {
	case m.Admin:
		head += " " + th.Add.Render("admin")
	case !m.Verified:
		head += " " + th.Delete.Render("unverified")
	}
	if m.Kind == api.Cover {
		head += th.Note.Render(fmt.Sprintf(" · cover letter of v%d", m.Version))
	}
	if m.Kind == api.Auto {
		head += th.Note.Render(" · automatic")
	}
	if m.Hidden != "" {
		head += " " + th.Delete.Render("[hidden: "+string(m.Hidden)+"]")
	}
	lines := []string{th.Rule.Render(strings.Repeat("─", max(min(t.width, 80), 10))), head, ""}
	text := strings.TrimRight(strings.ReplaceAll(m.Text, "\t", "    "), "\n")
	wrapped := ansi.Wrap(text, max(t.width-2, 20), "")
	for _, l := range strings.Split(wrapped, "\n") {
		if strings.HasPrefix(l, ">") {
			l = th.Note.Render(l)
		}
		lines = append(lines, "  "+l)
	}
	return append(lines, "")
}

// seriesLines is the shown version of the series: its versions, the
// target it is applied to and how that went, and its patches.
func (t *tab) seriesLines() []string {
	th, o := t.theme, t.open
	if len(o.t.Versions) == 0 {
		return []string{th.Note.Render("No patches came.")}
	}
	var vs []string
	for i, v := range o.t.Versions {
		name := fmt.Sprintf("v%d", v.N)
		if i == o.version {
			vs = append(vs, th.Cursor.Render("["+name+"]"))
		} else {
			vs = append(vs, th.Note.Render(name))
		}
	}
	v, _ := o.shownVersion()
	lines := []string{th.Note.Render("Versions ") + strings.Join(vs, " ")}
	if v.Have < v.Total {
		lines = append(lines, th.Delete.Render(fmt.Sprintf("%d of its %d patches came.", v.Have, v.Total)))
	}
	s := o.series[v.N]
	switch {
	case s == nil || (s.s == nil && s.err == nil):
		return append(lines, th.Note.Render("Reading the patches…"))
	case s.err != nil:
		return append(lines, th.Delete.Render("Could not read the patches: "+firstLine(s.err.Error())))
	}
	a := s.applied
	switch {
	case a == nil || a.working:
		lines = append(lines, th.Note.Render("Applying…"))
	case a.err != nil:
		lines = append(lines, th.Delete.Render("Could not apply it: "+firstLine(a.err.Error())))
	default:
		tg := a.target
		line := th.Note.Render("Target ") + th.Subject.Render(tg.Branch.Name) + " " + th.Hash.Render(short(tg.Branch.Hash)) +
			th.Note.Render(" ("+tg.Why+")")
		if v.Base != "" {
			switch {
			case tg.Behind == 0:
				line += th.Note.Render(" · its base-commit is the tip")
			case tg.Behind > 0:
				line += th.Note.Render(fmt.Sprintf(" · %d commits since its base-commit %s", tg.Behind, short(v.Base)))
			default:
				line += th.Note.Render(" · its base-commit " + short(v.Base) + " is not on it")
			}
		}
		lines = append(lines, line)
		lines = append(lines, t.resultLines(a, tg.Branch.Name)...)
	}
	lines = append(lines, "")
	for _, p := range s.s.Patches {
		lines = append(lines, th.Note.Render(fmt.Sprintf("  %d/%d ", p.Index, v.Total))+p.Title+th.Note.Render("  "+p.Author.String()))
	}
	return lines
}

// resultLines says how the series applied: the files it changes, or the
// hunk that did not apply, and where it was looked for.
func (t *tab) resultLines(a *applied, branch string) []string {
	th, r := t.theme, a.result
	f := r.Failure
	if f == nil {
		line := th.Add.Render(fmt.Sprintf("✓ Applies to %s: %s", branch, plural(len(r.Files), "file"))) + " " +
			th.Add.Render(fmt.Sprintf("+%d", a.added)) + " " + th.Delete.Render(fmt.Sprintf("−%d", a.deleted))
		if r.Moved > 0 {
			line += th.Note.Render(fmt.Sprintf(" · %s moved", plural(r.Moved, "hunk")))
		}
		return []string{line + th.Note.Render("  (d shows it)")}
	}
	lines := []string{th.Delete.Render("✗ Does not apply to " + branch + ": " + f.Error())}
	if len(f.Want) > 0 {
		lines = append(lines, th.Note.Render("  It looks for:"))
		for _, l := range f.Want {
			lines = append(lines, "    "+th.Delete.Render(strings.TrimRight(l, "\r\n")))
		}
		lines = append(lines, th.Note.Render(fmt.Sprintf("  The file has, from line %d:", f.NearStart)))
		for _, l := range f.Near {
			lines = append(lines, "    "+strings.TrimRight(l, "\r\n"))
		}
	}
	return lines
}

// rawLines is the shown version's patches as they were sent.
func (t *tab) rawLines() []string {
	th, o := t.theme, t.open
	v, _ := o.shownVersion()
	s := o.series[v.N]
	if s == nil || s.s == nil {
		return []string{th.Note.Render("Reading the patches…")}
	}
	var lines []string
	for _, p := range s.s.Patches {
		lines = append(lines, th.Rule.Render(strings.Repeat("─", max(min(t.width, 80), 10))),
			th.Subject.Render(fmt.Sprintf("%d/%d %s", p.Index, v.Total, p.Title))+th.Note.Render("  "+person(p.Author)), "")
		for _, l := range strings.Split(strings.TrimRight(p.Message, "\n"), "\n")[1:] {
			lines = append(lines, "  "+l)
		}
		lines = append(lines, "")
		for _, l := range strings.Split(strings.TrimRight(p.Diff, "\n"), "\n") {
			l = strings.ReplaceAll(l, "\t", "    ")
			switch {
			case strings.HasPrefix(l, "+++") || strings.HasPrefix(l, "---") || strings.HasPrefix(l, "diff --git"):
				lines = append(lines, th.Subject.Render(l))
			case strings.HasPrefix(l, "@@"):
				lines = append(lines, th.Hunk.Render(l))
			case strings.HasPrefix(l, "+"):
				lines = append(lines, th.Add.Render(l))
			case strings.HasPrefix(l, "-"):
				lines = append(lines, th.Delete.Render(l))
			default:
				lines = append(lines, l)
			}
		}
		lines = append(lines, "")
	}
	return lines
}

// pickLines is the branches, to apply the series to.
func (t *tab) pickLines() []string {
	th, o := t.theme, t.open
	lines := []string{th.Subject.Render("Apply it to")}
	for i, b := range o.branches {
		marker := "  "
		if i == o.pick {
			marker = th.Cursor.Render("> ")
		}
		lines = append(lines, marker+b.Name+" "+th.Hash.Render(short(b.Hash)))
	}
	return lines
}

func firstLine(s string) string {
	first, _, _ := strings.Cut(s, "\n")
	return first
}

func ago(now, t time.Time) string {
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
