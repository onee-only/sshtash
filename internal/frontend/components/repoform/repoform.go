// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

// Package repoform is the form a repository's name and description are
// typed into, and whether it is public or private chosen, to create one or
// to change one, each under its label. It
// checks the name the way the catalog will (metadata.ValidateName) as it is
// typed, saying what is wrong with it under it, and
// hands it to the screen to save (SubmitMsg), which reports back whether it
// was saved (Done).
//
// While it is focused it takes every key, so the screen sends them all to
// it: q, tab and ? are typed or move between the fields, and esc cancels.
package repoform

import (
	"errors"
	"strings"

	"charm.land/bubbles/v2/textinput"
	tea "charm.land/bubbletea/v2"
	"charm.land/lipgloss/v2"

	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/internal/storage/metadata"
)

// SubmitMsg asks the screen to save the form: the name and the description
// typed, trimmed, and whether the repository is private. The form waits,
// ignoring every key, until Done: the save is under way and cannot be taken
// back.
type SubmitMsg struct {
	Name        string
	Description string
	Private     bool
}

// CancelMsg tells the screen the form was left with esc, unsaved.
type CancelMsg struct{}

// Styles is how the form is drawn.
type Styles struct {
	Label   lipgloss.Style // a field's label
	Focused lipgloss.Style // the focused field's label
	Error   lipgloss.Style // why the form was not saved
	Note    lipgloss.Style // "Saving…", what the visibility means
}

// field is one of the form's fields.
type field int

const (
	fieldName field = iota
	fieldDescription
	fieldVisibility // public or private, switched rather than typed
	fields
)

// inputs is how many of the fields are typed into: those before
// fieldVisibility.
const inputs = fieldVisibility

// labels are the fields' labels.
var labels = [fields]string{"Name", "Description", "Visibility"}

// maxInputWidth caps how wide an input is drawn.
const maxInputWidth = 60

// Model is the form.
type Model struct {
	styles  Styles
	submit  string // what saving is called: "create", "save"
	inputs  [inputs]textinput.Model
	private bool
	focus   field
	focused bool   // taking keys
	saving  bool   // submitted, waiting for Done
	nameErr string // what is wrong with the name, shown under it
	descErr string // and with the description, under it
	err     string // why it was not saved, otherwise
}

// New returns an empty, unfocused form whose enter does submit ("create",
// "save").
func New(styles Styles, submit string) Model {
	m := Model{styles: styles, submit: submit}
	for i := range m.inputs {
		in := textinput.New()
		in.Prompt = ""
		st := in.Styles()
		st.Cursor.Blink = false
		in.SetStyles(st)
		m.inputs[i] = in
	}
	m.inputs[fieldName].CharLimit = metadata.MaxNameLength
	m.inputs[fieldName].Placeholder = "my-project"
	m.inputs[fieldDescription].CharLimit = metadata.MaxDescriptionLength
	m.inputs[fieldDescription].Placeholder = "optional"
	return m.SetWidth(maxInputWidth)
}

// Fill sets what the fields hold, as when changing a repository.
func (m Model) Fill(name, desc string, private bool) Model {
	m.inputs[fieldName].SetValue(name)
	m.inputs[fieldDescription].SetValue(desc)
	m.private = private
	return m
}

// SetWidth sets how many columns the form may take.
func (m Model) SetWidth(width int) Model {
	w := max(min(width, maxInputWidth), 1)
	for i := range m.inputs {
		m.inputs[i].SetWidth(w)
	}
	return m
}

// Focus starts taking keys, in the name field, with no error shown.
func (m Model) Focus() (Model, tea.Cmd) {
	m.focused, m.saving, m.err, m.descErr = true, false, "", ""
	m.nameErr = m.checkName(false)
	return m.focusOn(fieldName)
}

// Blur stops taking keys.
func (m Model) Blur() Model {
	m.focused, m.saving = false, false
	for i := range m.inputs {
		m.inputs[i].Blur()
	}
	return m
}

// Focused reports whether the form takes keys.
func (m Model) Focused() bool { return m.focused }

// Saving reports whether the form was submitted and waits for Done.
func (m Model) Saving() bool { return m.saving }

// Done ends a save: an error shows in the form, which takes keys again; on
// success the form blurs.
func (m Model) Done(err error) Model {
	if !m.saving {
		return m
	}
	m.saving = false
	switch {
	case errors.Is(err, metadata.ErrInvalid) && m.checkDescription() != "":
		m.descErr = message(err)
		m, _ = m.focusOn(fieldDescription)
		return m
	case errors.Is(err, metadata.ErrExists), errors.Is(err, metadata.ErrInvalid):
		m.nameErr = message(err) // the catalog's other reasons are the name's
		m, _ = m.focusOn(fieldName)
		return m
	case err != nil:
		m.err = message(err)
		return m
	}
	return m.Blur()
}

// Update handles the keys of a focused form.
func (m Model) Update(msg tea.Msg) (Model, tea.Cmd) {
	if paste, ok := msg.(tea.PasteMsg); ok {
		return m.paste(paste)
	}
	key, ok := msg.(tea.KeyPressMsg)
	if !m.focused || m.saving || !ok {
		return m, nil
	}
	switch key.String() {
	case "esc":
		m = m.Blur()
		return m, func() tea.Msg { return CancelMsg{} }
	case "tab", "down":
		return m.focusOn((m.focus + 1) % fields)
	case "shift+tab", "up":
		return m.focusOn((m.focus + fields - 1) % fields)
	case "enter":
		return m.submitForm()
	}
	if m.focus == fieldVisibility {
		switch key.String() {
		case "space", "left", "right", "h", "l":
			m.private = !m.private
		}
		return m, nil
	}
	var cmd tea.Cmd
	before := m.inputs[m.focus].Value()
	m.inputs[m.focus], cmd = m.inputs[m.focus].Update(msg)
	if m.focus == fieldName && m.inputs[fieldName].Value() != before {
		m.nameErr = m.checkName(false)
	}
	if m.focus == fieldDescription && m.inputs[fieldDescription].Value() != before {
		m.descErr = "" // until it is saved again
	}
	return m, cmd
}

// paste types what was pasted into the field focused, a text field: on one
// line, as the fields are.
func (m Model) paste(msg tea.PasteMsg) (Model, tea.Cmd) {
	if !m.focused || m.saving || m.focus == fieldVisibility {
		return m, nil
	}
	msg.Content = OneLine(msg.Content)
	var cmd tea.Cmd
	m.inputs[m.focus], cmd = m.inputs[m.focus].Update(msg)
	switch m.focus {
	case fieldName:
		m.nameErr = m.checkName(false)
	case fieldDescription:
		m.descErr = ""
	}
	return m, cmd
}

// OneLine is s, pasted text, on one line: the line breaks at its end gone,
// and those within it each a space.
func OneLine(s string) string {
	s = strings.TrimRight(s, "\r\n")
	return strings.NewReplacer("\r\n", " ", "\n", " ", "\r", " ").Replace(s)
}

// checkName is what is wrong with the name typed, "" if nothing. An empty
// name is wrong only when it is about to be saved (required), so a fresh
// form does not open on a complaint.
func (m Model) checkName(required bool) string {
	name := strings.TrimSpace(m.inputs[fieldName].Value())
	if name == "" && !required {
		return ""
	}
	if err := metadata.ValidateName(name); err != nil {
		return message(err)
	}
	return ""
}

// checkDescription is what is wrong with the description typed, "" if
// nothing: characters the catalog does not take, a no-break space say.
func (m Model) checkDescription() string {
	if err := metadata.ValidateDescription(strings.TrimSpace(m.inputs[fieldDescription].Value())); err != nil {
		return message(err)
	}
	return ""
}

// focusOn moves the cursor to field f.
func (m Model) focusOn(f field) (Model, tea.Cmd) {
	m.focus = f
	var cmd tea.Cmd
	for i := range m.inputs {
		if field(i) == f {
			cmd = m.inputs[i].Focus()
		} else {
			m.inputs[i].Blur()
		}
	}
	return m, cmd
}

// submitForm checks the fields and, if they pass, asks to save them.
func (m Model) submitForm() (Model, tea.Cmd) {
	name := strings.TrimSpace(m.inputs[fieldName].Value())
	desc := strings.TrimSpace(m.inputs[fieldDescription].Value())
	if m.nameErr = m.checkName(true); m.nameErr != "" {
		return m.focusOn(fieldName)
	}
	if m.descErr = m.checkDescription(); m.descErr != "" {
		return m.focusOn(fieldDescription)
	}
	m.saving, m.err = true, ""
	private := m.private
	return m, func() tea.Msg { return SubmitMsg{Name: name, Description: desc, Private: private} }
}

// message is how err reads in the form: the catalog's reasons without its
// "metadata: " prefix.
func message(err error) string {
	s := err.Error()
	for _, prefix := range []string{metadata.ErrInvalid.Error() + ": ", "metadata: "} {
		s = strings.TrimPrefix(s, prefix)
	}
	if s == "" {
		return s
	}
	return strings.ToUpper(s[:1]) + s[1:] + "."
}

// View draws each field under its label, what is wrong with the name or the
// description under it, then why the form was not saved, or that it is
// saving.
func (m Model) View() string {
	var lines []string
	for f := range fields {
		label := m.styles.Label
		if m.focused && f == m.focus {
			label = m.styles.Focused
		}
		if f > 0 {
			lines = append(lines, "")
		}
		lines = append(lines, label.Render(labels[f]))
		switch f {
		case fieldVisibility:
			lines = append(lines, Visibility(m.private), m.styles.Note.Render(Means(m.private)))
		default:
			lines = append(lines, m.inputs[f].View())
		}
		if f == fieldName && m.nameErr != "" {
			lines = append(lines, m.styles.Error.Render(m.nameErr))
		}
		if f == fieldDescription && m.descErr != "" {
			lines = append(lines, m.styles.Error.Render(m.descErr))
		}
	}
	switch {
	case m.saving:
		lines = append(lines, "", m.styles.Note.Render("Saving…"))
	case m.err != "":
		lines = append(lines, "", m.styles.Error.Render(m.err))
	}
	return strings.Join(lines, "\n")
}

// Hints are the focused form's key hints.
func (m Model) Hints() []keyhint.Binding {
	if m.saving {
		return nil
	}
	hints := []keyhint.Binding{keyhint.Bind("tab", "next field").Dropped(1)}
	if m.focus == fieldVisibility {
		hints = append(hints, keyhint.Bind("space", "switch"))
	}
	return append(hints, keyhint.Bind("enter", m.submit), keyhint.Bind("esc", "cancel"))
}

// Visibility is how a repository's visibility reads: the choice between
// public and private, marked.
func Visibility(private bool) string {
	if private {
		return "○ Public  ● Private"
	}
	return "● Public  ○ Private"
}

// Means is what a repository's visibility means.
func Means(private bool) string {
	if private {
		return "Only the admin can see and clone it."
	}
	return "Anyone can see and clone it."
}
