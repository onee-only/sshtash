// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"context"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"charm.land/bubbles/v2/viewport"
	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"

	"github.com/onee-only/sshtash/internal/frontend/detail/utils/browse"
	"github.com/onee-only/sshtash/internal/frontend/keyhint"
	"github.com/onee-only/sshtash/internal/git"
)

// The diff view shows what a commit changed, compared with its first parent.
// It opens over whatever was shown ("d" in History, the Code tab, the file
// view, or on a blamed line) and takes the content area like the file view:
// first a list of the changed files, git status style, then one file's diff
// at a time, with n/N for the next and previous file. esc (or q) goes back a
// step: from a file to the list, from the list to where the diff was opened.
// The commit is the diff's own, not the pinned revision, which it leaves as
// it is.
//
// b compares the commit against another ref (or a commit typed in the
// picker) instead of its parent: by default from where the two histories
// meet, as git diff base...commit does, so only what the commit's history
// brought is shown; . toggles to comparing the two trees directly
// (base..commit). esc from a comparison's list goes back to the commit's own
// diff.
//
// The list comes first, from the trees alone. Then the files are diffed one
// at a time in the background, the open one first, which fills in each
// row's +/- counts; a file opened later is shown at once. Only one job runs
// at a time, and closing the diff cancels it, though a file whose line diff
// has started is diffed to the end (see git.FileDiff).

// diffState is the open diff. commit is "" when no diff is open.
type diffState struct {
	commit string

	// base is the ref the commit is compared against; Full "" compares it
	// with its first parent. twoDot compares the trees directly rather
	// than from the merge base, and own is the cursor in the commit's own
	// diff, restored when the comparison is closed.
	base   git.Ref
	twoDot bool
	own    int

	listed  bool // the changes have arrived (cmp or err)
	cmp     git.Comparison
	changes []git.Change // cmp.Changes
	files   []fileResult // per change, its diff once computed
	err     error

	cursor, scroll int
	open           bool   // the file under the cursor is shown, not the list
	focus          string // a path to put the cursor on once the list arrives
	focusOpen      bool   // and to open
	busy           bool   // a file is being diffed in the background
	wrap           bool   // soft-wrap long lines instead of scrolling sideways

	// The open file's lines as laid out: the gutter's line numbers before
	// and after for each (0 = none), and the change they are for (-1 =
	// none).
	oldNo, newNo []int
	shown        int
}

// fileResult is one change's diff, once computed.
type fileResult struct {
	done bool
	diff git.FileDiff
	err  error
}

// changesLoadedMsg carries the files the open diff changed.
type changesLoadedMsg struct {
	id  uint64
	cmp git.Comparison
	err error
}

// fileDiffedMsg carries the diff of the change at index of the open diff.
type fileDiffedMsg struct {
	id    uint64
	index int
	diff  git.FileDiff
	err   error
}

// openDiff shows the diff of commit, opening the file at focus (if it is
// among the changes) once the list arrives.
func (m Model) openDiff(commit, focus string) (Model, tea.Cmd) {
	return m.showDiff(diffState{commit: commit, focus: focus, focusOpen: focus != ""})
}

// showDiff shows d, a diff not yet listed, listing its changes.
func (m Model) showDiff(d diffState) (Model, tea.Cmd) {
	m.stopDiff()
	d.shown = -1
	m.diff = d
	return m, m.listChangesCmd()
}

// compareWith compares the open diff's commit against base, keeping the
// cursor (or the open file) on the same path if the comparison has it.
func (m Model) compareWith(base git.Ref) (Model, tea.Cmd) {
	d := m.diff
	next := diffState{commit: d.commit, base: base, twoDot: d.twoDot, own: d.own, wrap: d.wrap}
	if d.base.Full == "" {
		next.own = d.cursor
	}
	if d.cursor < len(d.changes) {
		next.focus, next.focusOpen = d.changes[d.cursor].Path(), d.open
	}
	return m.showDiff(next)
}

// toggleDots switches the comparison between from the merge base and
// directly, when the two differ.
func (m Model) toggleDots() (Model, tea.Cmd) {
	if !m.diff.dotsMatter() {
		return m, nil
	}
	m.diff.twoDot = !m.diff.twoDot
	return m.compareWith(m.diff.base)
}

// dotsMatter reports whether the diff is a comparison whose two ways (from
// the merge base, or directly) differ: not when the base is an ancestor of
// the commit, nor when they share no history.
func (d diffState) dotsMatter() bool {
	return d.base.Full != "" && d.listed && d.err == nil && !d.cmp.Linear && !d.cmp.Unrelated
}

// closeDiff closes the diff view, returning to what was under it.
func (m *Model) closeDiff() {
	m.stopDiff()
	m.diff = diffState{}
}

// stopDiff cancels the diff's background job, if any; its reply is then
// dropped.
func (m *Model) stopDiff() {
	if m.diffStop != nil {
		m.diffStop()
	}
	m.diffStop = nil
	m.diff.busy = false
	m.req.diffList, m.req.diffFile = 0, 0
}

// diffCtx is a context for the diff's next background job, cancelled by
// stopDiff.
func (m *Model) diffCtx() context.Context {
	ctx, cancel := context.WithCancel(m.ctx)
	m.diffStop = cancel
	return ctx
}

// listChangesCmd lists the files the open diff changed.
func (m *Model) listChangesCmd() tea.Cmd {
	id := track(&m.req.diffList)
	g, commit, ctx := m.git, m.diff.commit, m.diffCtx()
	base, mergeBase := m.diff.base.Full, !m.diff.twoDot
	return func() tea.Msg {
		cmp, err := g.Compare(ctx, base, commit, mergeBase)
		return changesLoadedMsg{id: id, cmp: cmp, err: err}
	}
}

// applyChanges shows the list of changes, opening the focused file.
func (m *Model) applyChanges(msg changesLoadedMsg) {
	m.stopDiff() // done; releases the context
	d := &m.diff
	d.listed, d.cmp, d.changes, d.err = true, msg.cmp, msg.cmp.Changes, msg.err
	d.files = make([]fileResult, len(d.changes))
	d.cursor = max(min(d.cursor, len(d.changes)-1), 0)
	if d.focus == "" {
		return
	}
	focus, open := d.focus, d.focusOpen
	d.focus, d.focusOpen = "", false
	if i := slices.IndexFunc(d.changes, func(c git.Change) bool { return c.To == focus || c.From == focus }); i >= 0 {
		d.cursor, d.open = i, open
		if open {
			m.layoutDiff(true)
		}
		return
	}
	if msg.err == nil && open {
		m.fileNotice = focus + " is not changed here."
	}
}

// diffWant is the change to diff next in the background: the open one, else
// the first on screen not yet diffed, else the first anywhere, or -1 when
// there is none.
func (m Model) diffWant() int {
	d := m.diff
	if d.commit == "" || !d.listed {
		return -1
	}
	if d.open && d.cursor < len(d.files) && !d.files[d.cursor].done {
		return d.cursor
	}
	start := max(min(d.scroll, len(d.files)), 0)
	end := min(start+max(m.contentH, 1), len(d.files))
	if i := slices.IndexFunc(d.files[start:end], func(f fileResult) bool { return !f.done }); i >= 0 {
		return start + i
	}
	return slices.IndexFunc(d.files, func(f fileResult) bool { return !f.done })
}

// diffCmd starts diffing the next file in the background, if there is one
// and nothing else is running.
func (m *Model) diffCmd() tea.Cmd {
	i := m.diffWant()
	if i < 0 || m.diff.busy {
		return nil
	}
	m.diff.busy = true
	id := track(&m.req.diffFile)
	g, c, ctx := m.git, m.diff.changes[i], m.diffCtx()
	return func() tea.Msg {
		d, err := g.FileDiff(ctx, c, browse.MaxBlobSize)
		return fileDiffedMsg{id: id, index: i, diff: d, err: err}
	}
}

// applyFileDiff stores a file's diff, showing it if it is the open file.
func (m *Model) applyFileDiff(msg fileDiffedMsg) {
	m.stopDiff() // done; releases the context
	if msg.index >= len(m.diff.files) {
		return
	}
	// The slice is shared with older copies of the Model; they are not
	// used again.
	m.diff.files[msg.index] = fileResult{done: true, diff: msg.diff, err: msg.err}
	if m.diff.open && m.diff.cursor == msg.index {
		m.layoutDiff(true)
	}
}

// handleDiffKey handles keys while the diff view is open, except esc and q
// (see diffBack).
func (m Model) handleDiffKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	d := &m.diff
	switch msg.String() {
	case "b":
		return m.openComparePicker()
	case ".":
		return m.toggleDots()
	}
	if d.open {
		vp := &m.diffVP
		if scrollKey(vp, msg.String()) {
			return m, nil
		}
		switch msg.String() {
		case "n":
			m.moveDiffFile(1)
		case "N":
			m.moveDiffFile(-1)
		case "w":
			d.wrap = !d.wrap
			m.layoutDiff(true)
		}
		return m, nil
	}
	if !d.listed || len(d.changes) == 0 {
		return m, nil
	}
	page := max(m.contentH, 1)
	switch msg.String() {
	case "up", "k":
		d.cursor = max(d.cursor-1, 0)
	case "down", "j":
		d.cursor = min(d.cursor+1, len(d.changes)-1)
	case "pgup":
		d.cursor = max(d.cursor-page, 0)
	case "pgdown":
		d.cursor = min(d.cursor+page, len(d.changes)-1)
	case "g", "home":
		d.cursor = 0
	case "G", "end":
		d.cursor = len(d.changes) - 1
	case "enter", "space", "right", "l":
		d.open = true
		m.layoutDiff(true)
	}
	return m, nil
}

// diffBack is esc (or q) in the diff view: from a file back to the list,
// from a comparison's list back to the commit's own diff, and from that back
// to where the diff was opened.
func (m Model) diffBack() (Model, tea.Cmd) {
	d := m.diff
	switch {
	case d.open:
		m.diff.open = false
		return m, nil
	case d.base.Full != "":
		return m.showDiff(diffState{commit: d.commit, cursor: d.own, wrap: d.wrap})
	}
	m.closeDiff()
	return m, nil
}

// moveDiffFile shows the file delta away from the open one, if there is one.
func (m *Model) moveDiffFile(delta int) {
	if i := m.diff.cursor + delta; i >= 0 && i < len(m.diff.changes) {
		m.diff.cursor = i
		m.layoutDiff(true)
	}
}

// layoutDiff sizes the diff viewport to the content area and, with reset,
// fills it with the open file's diff.
func (m *Model) layoutDiff(reset bool) {
	vp := &m.diffVP
	vp.SetWidth(max(m.width, 1))
	vp.SetHeight(m.contentH)
	d := &m.diff
	if !reset || !d.open || d.cursor >= len(d.changes) {
		return
	}
	f := d.files[d.cursor]
	if d.shown != d.cursor { // another file starts at its top
		vp.GotoTop()
	}
	d.shown = d.cursor
	y := vp.YOffset()

	vp.LeftGutterFunc = viewport.NoGutter
	vp.SoftWrap = false
	vp.SetHorizontalStep(0)
	vp.SetXOffset(0)
	d.oldNo, d.newNo = nil, nil
	if note := m.diffNote(d.changes[d.cursor], f); note != "" {
		vp.SetContent(m.styles.dim.Render(note))
		return
	}

	lines := m.diffLines(f.diff)
	vp.LeftGutterFunc = m.diffGutter()
	vp.SoftWrap = d.wrap
	if !d.wrap {
		vp.SetHorizontalStep(fileHorizontalStep)
		if pad := sidePad(vp, false); pad != "" {
			lines[widestLine(lines)] += pad
		}
	}
	vp.SetContentLines(lines)
	vp.SetYOffset(y)
}

// diffNote is what the diff view shows in place of a file's hunks, or ""
// when it has hunks to show.
func (m Model) diffNote(c git.Change, f fileResult) string {
	switch {
	case !f.done:
		return "Diffing…"
	case f.err != nil:
		return "Failed to diff:\n" + f.err.Error()
	case f.diff.TooLarge:
		return "File too large to display (" + tooLargeNote + ")."
	case f.diff.Binary:
		return "Binary file not shown."
	case len(f.diff.Hunks) > 0:
		return ""
	case c.Status == git.ChangeRenamed:
		return "Renamed without changes."
	case c.Status == git.ChangeAdded || c.Status == git.ChangeDeleted:
		return "(empty file)"
	}
	return "No changes to the content."
}

// diffLines lays out a file's hunks, each led by its "@@" header, and fills
// in the gutter's line numbers. Lines are painted by prefixing the style's
// escape sequence, which is much cheaper than rendering each through
// lipgloss.
func (m *Model) diffLines(fd git.FileDiff) []string {
	var lines []string
	var oldNo, newNo []int
	add, del, hunk := m.styles.diffAddOpen, m.styles.diffDeleteOpen, m.styles.diffHunkOpen
	for _, h := range fd.Hunks {
		lines = append(lines, hunk+fmt.Sprintf("@@ -%s +%s @@", hunkRange(h.OldStart, h.OldCount), hunkRange(h.NewStart, h.NewCount))+sgrReset)
		oldNo, newNo = append(oldNo, 0), append(newNo, 0)
		o, n := h.OldStart, h.NewStart
		for _, l := range h.Lines {
			text := expandTabs(strings.TrimSuffix(l.Text, "\r"))
			switch l.Op {
			case git.DiffAdd:
				n++
				lines = append(lines, add+"+"+text+sgrReset)
				oldNo, newNo = append(oldNo, 0), append(newNo, n)
			case git.DiffDelete:
				o++
				lines = append(lines, del+"-"+text+sgrReset)
				oldNo, newNo = append(oldNo, o), append(newNo, 0)
			default:
				o, n = o+1, n+1
				lines = append(lines, " "+text)
				oldNo, newNo = append(oldNo, o), append(newNo, n)
			}
		}
	}
	m.diff.oldNo, m.diff.newNo = oldNo, newNo
	return lines
}

// sgrReset ends a painted line.
const sgrReset = "\x1b[m"

// hunkRange is one side of a hunk header, as git writes it: the 1-based
// first line and the count, the count left out when it is 1, and the line
// before the hunk when it is empty.
func hunkRange(start, count int) string {
	switch count {
	case 0:
		return strconv.Itoa(start) + ",0"
	case 1:
		return strconv.Itoa(start + 1)
	}
	return strconv.Itoa(start+1) + "," + strconv.Itoa(count)
}

// diffGutter is the open diff's gutter: each line's number before and after
// the commit, blank where the line is not on that side, and a rule.
func (m Model) diffGutter() viewport.GutterFunc {
	oldNo, newNo := m.diff.oldNo, m.diff.newNo
	most := 0
	for i := range oldNo {
		most = max(most, oldNo[i], newNo[i])
	}
	digits := len(strconv.Itoa(most))
	style := m.styles.lineNumber
	num := func(n int) string {
		if n == 0 {
			return strings.Repeat(" ", digits)
		}
		return fmt.Sprintf("%*d", digits, n)
	}
	return func(c viewport.GutterContext) string {
		if c.Soft || c.Index >= len(oldNo) {
			return style.Render(strings.Repeat(" ", 2*digits+1) + " │ ")
		}
		return style.Render(num(oldNo[c.Index]) + " " + num(newNo[c.Index]) + " │ ")
	}
}

// diffBar replaces the tab bar while the diff is open: what is compared with
// what, the open file below it when there is one, and the same rule.
func (m Model) diffBar() string {
	rule := m.styles.tabRule.Render(strings.Repeat("─", m.maxWidth()))
	var tail string
	if m.fileNotice != "" {
		tail = "  " + m.styles.dim.Render(m.fileNotice)
	}
	d := m.diff
	if !d.open || d.cursor >= len(d.changes) {
		return m.compareLine(tail) + "\n" + rule
	}
	return m.compareLine("") + "\n" + m.diffFileLine(tail) + "\n" + rule
}

// compareLine is the diff bar's first line: the commit compared from, an
// arrow, and the commit compared to, then for a comparison how many files
// changed, and tail.
//
// The commit compared from is the commit's parent ("empty tree" for a root
// commit), or the base it is compared against: the base's merge base with the
// commit when compared that way. The commit compared to goes by the pinned
// ref's name too when it is that ref's tip.
func (m Model) compareLine(tail string) string {
	d := m.diff
	st := m.styles
	listed := d.listed && d.err == nil
	side := func(name, hash string) string {
		switch {
		case hash == "":
			return st.subject.Render(name)
		case name == "":
			return st.hash.Render(git.ShortHash(hash))
		}
		return st.subject.Render(name) + " " + st.hash.Render(git.ShortHash(hash))
	}

	var from string
	switch {
	case d.base.Full == "" && !listed:
		from = st.dim.Render("parent")
	case d.base.Full == "" && d.cmp.Base == "":
		from = st.dim.Render("empty tree")
	case d.base.Full == "":
		from = st.dim.Render("parent ") + side("", d.cmp.Base)
	case !listed:
		from = side(d.base.Name, "")
	case d.cmp.MergeBase && !d.cmp.Linear:
		from = st.dim.Render("merge base ") + side("", d.cmp.Base) + st.dim.Render(" of ") + side(d.base.Name, "")
	case d.base.Kind == git.RefCommit: // its name is its hash
		from = side("", d.cmp.Base)
	default:
		from = side(d.base.Name, d.cmp.Base)
	}

	headName := ""
	if d.commit == m.rev && m.ref.Kind != git.RefCommit {
		headName = m.ref.Name
	}
	line := from + st.dim.Render(" → ") + side(headName, d.commit)

	if d.base.Full != "" {
		if listed {
			files := fmt.Sprintf("%d files", len(d.changes))
			if len(d.changes) == 1 {
				files = "1 file"
			}
			if d.cmp.Unrelated {
				files = "no common history · " + files
			}
			line += st.dim.Render("  " + files)
		}
	}
	return line + tail
}

// diffFileLine is the diff bar's line for the open file: its path, status,
// counts and place among the files, then tail.
func (m Model) diffFileLine(tail string) string {
	d := m.diff
	c := d.changes[d.cursor]
	info := "  " + m.statusLetter(c.Status) + "  " + m.diffStat(d.files[d.cursor]) +
		m.styles.dim.Render(fmt.Sprintf("  %d/%d", d.cursor+1, len(d.changes)))
	room := m.maxWidth() - ansi.StringWidth(info) - ansi.StringWidth(tail)
	return m.styles.filePath.Render(truncateLeft(changeLabel(c), max(room, minPathWidth))) + info + tail
}

// changeLabel names a change: its path, or both paths for a rename.
func changeLabel(c git.Change) string {
	if c.Status == git.ChangeRenamed {
		return c.From + " → " + c.To
	}
	return c.Path()
}

// statusLetter is a change's status, colored.
func (m Model) statusLetter(s git.ChangeStatus) string {
	switch s {
	case git.ChangeAdded:
		return m.styles.diffAdd.Render(s.Letter())
	case git.ChangeDeleted:
		return m.styles.diffDelete.Render(s.Letter())
	case git.ChangeRenamed:
		return m.styles.entryDir.Render(s.Letter())
	}
	return m.styles.hash.Render(s.Letter())
}

// diffStat is a change's line counts, or what stands in for them.
func (m Model) diffStat(f fileResult) string {
	switch {
	case !f.done:
		return m.styles.dim.Render("…")
	case f.err != nil:
		return m.styles.dim.Render("failed")
	case f.diff.Binary:
		return m.styles.dim.Render("binary")
	case f.diff.TooLarge:
		return m.styles.dim.Render("too large")
	}
	var parts []string
	if f.diff.Added > 0 || f.diff.Deleted == 0 {
		parts = append(parts, m.styles.diffAdd.Render("+"+strconv.Itoa(f.diff.Added)))
	}
	if f.diff.Deleted > 0 {
		parts = append(parts, m.styles.diffDelete.Render("−"+strconv.Itoa(f.diff.Deleted)))
	}
	return strings.Join(parts, " ")
}

// diffView renders the diff's content area: the list, or the open file.
func (m Model) diffView(height int) string {
	d := m.diff
	switch {
	case !d.listed:
		return fitHeight(m.styles.dim.Render("Loading…"), height)
	case d.err != nil:
		return fitHeight(m.styles.dim.Render("Failed to list changes:\n"+d.err.Error()), height)
	case len(d.changes) == 0:
		return fitHeight(m.styles.dim.Render("(no changes)"), height)
	case d.open:
		return fitHeight(m.diffVP.View(), height)
	}
	start := max(min(d.scroll, len(d.changes)), 0)
	end := min(start+height, len(d.changes))
	rows := make([]string, 0, height)
	for i := start; i < end; i++ {
		rows = append(rows, m.changeRow(i))
	}
	return strings.Join(window(rows, 0, height), "\n")
}

// changeRow renders one row of the list: a cursor marker, the status, the
// path (cut from the left when it is long) and, at the right edge, the line
// counts.
func (m Model) changeRow(i int) string {
	marker := "  "
	if i == m.diff.cursor {
		marker = m.styles.cursor.Render("> ")
	}
	c := m.diff.changes[i]
	stat := m.diffStat(m.diff.files[i])
	room := m.maxWidth() - 2 - 3 - 2 - ansi.StringWidth(stat)
	label := truncateLeft(changeLabel(c), max(room, minPathWidth))
	left := marker + m.statusLetter(c.Status) + "  " + m.styles.entryFile.Render(label)
	gap := max(m.maxWidth()-ansi.StringWidth(left)-ansi.StringWidth(stat), 2)
	return left + strings.Repeat(" ", gap) + stat
}

// diffHints are the key hints for the diff view.
func (m Model) diffHints() []keyhint.Binding {
	d := m.diff
	if d.open {
		hints := []keyhint.Binding{keyhint.Bind("↑/↓", "scroll")}
		if !d.wrap {
			hints = append(hints, keyhint.Bind("←/→", "pan").Dropped(3))
		}
		desc := "wrap"
		if d.wrap {
			desc = "no wrap"
		}
		return append(hints,
			keyhint.Bind("n/N", "next/prev file").Dropped(1),
			keyhint.Bind("w", desc).Dropped(2),
			keyhint.Bind("esc/q", "files"))
	}
	var hints []keyhint.Binding
	if d.listed && len(d.changes) > 0 {
		hints = append(hints, keyhint.Bind("↑/↓", "move"), keyhint.Bind("enter", "diff"))
	}
	if d.base.Full == "" {
		return append(hints, keyhint.Bind("b", "compare").Dropped(2), keyhint.Bind("esc/q", "close"))
	}
	hints = append(hints, keyhint.Bind("b", "base").Dropped(2))
	if d.dotsMatter() {
		desc := "direct"
		if d.twoDot {
			desc = "from merge base"
		}
		hints = append(hints, keyhint.Bind(".", desc).Dropped(2))
	}
	return append(hints, keyhint.Bind("esc/q", "commit"))
}

// scrollKey scrolls vp for the scrolling keys the file and diff views share,
// reporting whether key was one of them.
func scrollKey(vp *viewport.Model, key string) bool {
	switch key {
	case "up", "k":
		vp.ScrollUp(1)
	case "down", "j":
		vp.ScrollDown(1)
	case "pgup":
		vp.PageUp()
	case "pgdown":
		vp.PageDown()
	case "ctrl+u":
		vp.HalfPageUp()
	case "ctrl+d":
		vp.HalfPageDown()
	case "g", "home":
		vp.GotoTop()
	case "G", "end":
		vp.GotoBottom()
	case "left", "h":
		vp.ScrollLeft(fileHorizontalStep)
	case "right", "l":
		vp.ScrollRight(fileHorizontalStep)
	default:
		return false
	}
	return true
}
