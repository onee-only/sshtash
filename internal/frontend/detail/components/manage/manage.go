// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package manage is the detail screen's Manage tab: the repository's
// name, description and visibility, changed in a form (e); the plugins'
// sections of it, selected to be used (s); and the repository deleted (D)
// once its name is typed to confirm.
//
// Changes are saved off the UI goroutine, through an Editor. The tab tells
// the screen what was saved (UpdatedMsg) and what was deleted (DeletedMsg).
// While a form, a section or the confirmation takes keys (Typing) the
// screen sends them all to the tab: esc and q are typed, or step back.
package manage

import (
	"context"
	"errors"
	"strings"
	"sync/atomic"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/components/repoform"
	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/cursor"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/frontend/utils/widget"
	"github.com/onee-only/sshtash/internal/repos"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// Editor changes and deletes repositories; *repos.Manager is one. Its
// methods block, and run off the UI goroutine.
type Editor interface {
	Update(ctx context.Context, name string, c repos.Change) (metadata.Repo, error)
	Delete(ctx context.Context, name string) error
}

// UpdatedMsg tells the screen the repository was saved as Repo, renamed
// perhaps.
type UpdatedMsg struct{ Repo metadata.Repo }

// DeletedMsg tells the screen the repository was deleted. Err, if not nil,
// says what went wrong after it left the catalog (repos.ErrStorageLeft).
type DeletedMsg struct {
	Repo metadata.Repo
	Err  error
}

// Styles are the tab's styles.
type Styles struct {
	Label   lipgloss.Style // a field's label
	Value   lipgloss.Style // a field's value
	Note    lipgloss.Style // dim notes
	Heading lipgloss.Style // a section's heading
	Danger  lipgloss.Style // the heading of the section that deletes
	Error   lipgloss.Style // why something was not done
	Form    repoform.Styles
}

// tabs numbers the tabs, process-wide, so that a reply for another
// screen's tab is not this one's.
var tabs atomic.Uint64

// savedMsg is the Editor's answer to a save.
type savedMsg struct {
	tab  uint64 // the tab that saved it
	name string // the repository saved, by the name it had
	repo metadata.Repo
	err  error
}

// deletedMsg is the Editor's answer to a delete.
type deletedMsg struct {
	tab  uint64 // the tab that deleted it
	repo metadata.Repo
	err  error
}

// mode is what the tab is doing.
type mode int

const (
	viewing   mode = iota
	editing        // the form takes keys
	selecting      // a section is selected, and has the keys
	deleting       // the confirmation takes keys
)

// Model is the Manage tab. Its zero value is not usable; build it with
// New.
type Model struct {
	ctx    context.Context
	id     uint64 // the tab's, in its replies
	styles Styles
	editor Editor
	width  int
	height int // how many lines the tab may take
	offset int // the first line shown

	repo    metadata.Repo
	mode    mode
	form    repoform.Model
	confirm textinput.Model
	busy    bool   // deleting: the delete is under way
	err     string // deleting: why it was not done

	sections []section // the plugins' (see WithSections)
	at       int       // selecting: the section selected

	lines int // how many lines the tab is, as last laid out (see follow)
}

// New builds the tab for repo, saving through editor in ctx. A nil editor
// leaves the tab unavailable (Available).
func New(ctx context.Context, st Styles, editor Editor, repo metadata.Repo) Model {
	in := textinput.New()
	in.Prompt = ""
	in.CharLimit = metadata.MaxNameLength
	is := in.Styles()
	is.Cursor.Blink = false
	in.SetStyles(is)
	return Model{
		ctx:     ctx,
		id:      tabs.Add(1),
		styles:  st,
		editor:  editor,
		repo:    repo,
		form:    repoform.New(st.Form, "save"),
		confirm: in,
		width:   1,
		height:  1 << 20, // all, until SetSize
	}
}

// Available reports whether the screen offers the tab: whether it has an
// Editor to save through.
func (m Model) Available() bool { return m.editor != nil }

// Typing reports whether the tab takes every key: a form, a section or
// the confirmation does.
func (m Model) Typing() bool { return m.mode != viewing }

// SetSize sets how many columns and lines the tab may take: it scrolls to
// show the rest.
func (m Model) SetSize(width, height int) Model {
	m.width, m.height = max(width, 1), max(height, 1)
	m.form = m.form.SetWidth(m.width)
	m.confirm.SetWidth(max(min(m.width, metadata.MaxNameLength), 1))
	return m.sized().follow()
}

// Update handles the tab's keys and the answers of its Editor, laying the
// tab out again after any of them (see follow); not after what is not the
// tab's.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg.(type) {
	case repoform.SubmitMsg, repoform.CancelMsg, savedMsg, deletedMsg,
		sectionMsg, tea.KeyPressMsg, tea.PasteMsg:
		m, cmd := m.update(msg)
		return m.follow(), cmd
	}
	return m, nil
}

func (m Model) update(msg tea.Msg) (Model, tea.Cmd) {
	switch msg := msg.(type) {
	case repoform.SubmitMsg: // the form submits only while editing
		return m, m.save(msg)
	case repoform.CancelMsg:
		m.mode = viewing
		return m, nil
	case savedMsg:
		if msg.tab != m.id || msg.name != m.repo.Name {
			return m, nil
		}
		m.form = m.form.Done(msg.err)
		if msg.err != nil {
			return m, nil
		}
		m.repo, m.mode = msg.repo, viewing
		repo := msg.repo
		// The sections hold the repository as it was.
		m, told := m.toSections(ext.RenamedMsg{Repo: repo})
		return m, tea.Batch(told, func() tea.Msg { return UpdatedMsg{Repo: repo} })
	case deletedMsg:
		if msg.tab != m.id || msg.repo.Name != m.repo.Name || !m.busy {
			return m, nil
		}
		m.busy = false
		if msg.err != nil && !errors.Is(msg.err, repos.ErrStorageLeft) {
			m.err = message(msg.err)
			return m, nil
		}
		m.mode = viewing
		return m, func() tea.Msg {
			return DeletedMsg{
				Repo: msg.repo,
				Err:  msg.err,
			}
		}
	case sectionMsg:
		return m.replied(msg)
	case tea.KeyPressMsg:
		return m.key(msg)
	case tea.PasteMsg:
		return m.paste(msg)
	}
	return m, nil
}

// paste types what was pasted into the field being typed in: the form's,
// a section's, or the name confirming a deletion.
func (m Model) paste(msg tea.PasteMsg) (Model, tea.Cmd) {
	var cmd tea.Cmd
	switch {
	case m.mode == editing:
		m.form, cmd = m.form.Update(msg)
	case m.mode == selecting:
		return m.updateSection(m.at, msg)
	case m.mode == deleting && !m.busy:
		msg.Content = widget.OneLine(msg.Content)
		m.confirm, cmd = m.confirm.Update(msg)
	}
	return m, cmd
}

// key handles a key press.
func (m Model) key(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	switch m.mode {
	case editing:
		var cmd tea.Cmd
		m.form, cmd = m.form.Update(msg)
		return m, cmd
	case selecting:
		return m.sectionKey(msg)
	case deleting:
		return m.confirmKey(msg)
	}
	switch msg.String() {
	case "s":
		if len(m.sections) > 0 {
			return m.selectSection(0)
		}
	case "up", "k", "down", "j", "pgup", "pgdown", "ctrl+u", "ctrl+d", "g", "home", "G", "end":
		m.offset, _ = cursor.Scroll(msg.String(), m.offset, m.lines, m.height)
	case "e", "enter":
		var cmd tea.Cmd
		m.form, cmd = m.form.Fill(m.repo.Name, m.repo.Description, m.repo.Private).Focus()
		m.mode = editing
		return m, cmd
	case "D":
		m.mode, m.err = deleting, ""
		m.confirm.Reset()
		return m, m.confirm.Focus()
	}
	return m, nil
}

// confirmKey handles a key while the deletion waits to be confirmed: enter
// deletes once the repository's name is typed, esc cancels.
func (m Model) confirmKey(msg tea.KeyPressMsg) (Model, tea.Cmd) {
	if m.busy {
		return m, nil // under way: it cannot be taken back
	}
	switch msg.String() {
	case "esc":
		m.mode = viewing
		m.confirm.Blur()
		return m, nil
	case "enter":
		if m.confirm.Value() != m.repo.Name {
			m.err = "Type the repository's name, " + m.repo.Name + ", to delete it."
			return m, nil
		}
		m.busy, m.err = true, ""
		return m, m.remove()
	}
	var cmd tea.Cmd
	m.confirm, cmd = m.confirm.Update(msg)
	return m, cmd
}

// save saves the form.
func (m Model) save(msg repoform.SubmitMsg) tea.Cmd {
	ctx, editor, name, tab := m.ctx, m.editor, m.repo.Name, m.id
	return func() tea.Msg {
		repo, err := editor.Update(ctx, name, repos.Change{
			Name:        msg.Name,
			Description: msg.Description,
			Private:     msg.Private,
		})
		return savedMsg{
			tab:  tab,
			name: name,
			repo: repo,
			err:  err,
		}
	}
}

// remove deletes the repository.
func (m Model) remove() tea.Cmd {
	ctx, editor, repo, tab := m.ctx, m.editor, m.repo, m.id
	return func() tea.Msg {
		return deletedMsg{
			tab:  tab,
			repo: repo,
			err:  editor.Delete(ctx, repo.Name),
		}
	}
}

// message is how err reads in the tab.
func message(err error) string {
	s := strings.TrimPrefix(err.Error(), "metadata: ")
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// View draws the tab, as much of it as fits: scrolled as far as it was, or
// to show what takes keys (see render).
func (m Model) View() string {
	lines, _, _ := m.render()
	off := m.scrolled(len(lines))
	return strings.Join(lines[off:min(off+m.height, len(lines))], "\n")
}

// scrolled is the offset of the first line shown, of total.
func (m Model) scrolled(total int) int {
	return max(min(m.offset, total-m.height), 0)
}

// follow is m scrolled as little as may be to show what takes keys; as
// far as it was, viewing, but no further than the end.
func (m Model) follow() Model {
	lines, start, end := m.render()
	m.lines = len(lines)
	m.offset = m.scrolled(len(lines))
	if m.mode != viewing {
		m.offset = cursor.Follow(m.offset, start, end, len(lines), m.height)
	}
	return m
}

// render is the whole tab, in lines: the repository's name, description
// and visibility (or the form changing them), the plugins' sections, then
// the section that deletes it (or its confirmation); and the lines start to
// end of it that take keys, if any do.
func (m Model) render() (lines []string, start, end int) {
	st := m.styles
	var b strings.Builder
	at := func() int { return strings.Count(b.String(), "\n") }
	b.WriteString(st.Heading.Render("Repository") + "\n\n")
	if m.mode == editing {
		b.WriteString(m.form.View())
	} else {
		desc := st.Value.Render(m.repo.Description)
		if m.repo.Description == "" {
			desc = st.Note.Render("none")
		}
		b.WriteString(st.Label.Render("Name") + "\n" + st.Value.Render(m.repo.Name) + "\n\n")
		visibility := "Public"
		if m.repo.Private {
			visibility = "Private"
		}
		b.WriteString(st.Label.Render("Description") + "\n" + desc + "\n\n")
		b.WriteString(st.Label.Render("Visibility") + "\n" + st.Value.Render(visibility) + "\n" + st.Note.Render(repoform.Means(m.repo.Private)))
	}
	if m.mode == editing {
		end = at()
	}
	if s, e, ok := m.sectionsView(&b); ok {
		start, end = s, e
	}
	b.WriteString("\n\n\n")
	deleteAt := at()
	b.WriteString(st.Danger.Render("Delete") + "\n\n")
	if m.mode != deleting {
		b.WriteString(st.Note.Render("Deleting a repository removes it and all its history, for good."))
	} else {
		b.WriteString("Type " + st.Value.Render(m.repo.Name) + " to delete it, for good:\n")
		b.WriteString(m.confirm.View())
		switch {
		case m.busy:
			b.WriteString("\n\n" + st.Note.Render("Deleting…"))
		case m.err != "":
			b.WriteString("\n\n" + st.Error.Render(m.err))
		}
		start, end = deleteAt, at()
	}
	return strings.Split(b.String(), "\n"), start, end
}

// Hints are the tab's own key hints.
func (m Model) Hints() []keyhint.Binding {
	switch {
	case m.mode == editing:
		return m.form.Hints()
	case m.mode == selecting:
		return m.sectionHints()
	case m.mode == deleting && m.busy:
		return nil
	case m.mode == deleting:
		return []keyhint.Binding{keyhint.Bind("enter", "delete"), keyhint.Bind("esc", "cancel")}
	}
	var hints []keyhint.Binding
	if m.lines > m.height {
		hints = append(hints, keyhint.Bind("↑/↓", "scroll").Dropped(2))
	}
	hints = append(hints, keyhint.Bind("e", "edit"))
	if len(m.sections) > 0 {
		hints = append(hints, keyhint.Bind("s", "plugins"))
	}
	return append(hints, keyhint.Bind("D", "delete").Dropped(1))
}
