// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package manage_test

import (
	"fmt"
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"

	"github.com/onee-only/sshtash/internal/frontend/ext"
	"github.com/onee-only/sshtash/internal/frontend/utils/keyhint"
	"github.com/onee-only/sshtash/tests/utils/drive"
)

// fake is a section: it says what it was told, typing once i is pressed
// until esc.
type fake struct {
	name     string
	height   int
	lines    int      // drawn, besides what it was told
	ready    []string // the readyMsgs told
	selected bool
	typing   bool
	keys     []string
	pasted   string
	renamed  string
}

// readyMsg is a fake's Init's reply.
type readyMsg struct{ name string }

func (f fake) Init() tea.Cmd {
	name := f.name
	return func() tea.Msg { return readyMsg{name: name} }
}
func (f fake) Title() string { return f.name }
func (f fake) SetSize(_, height int) ext.Section {
	f.height = height
	return f
}
func (f fake) Typing() bool { return f.typing }
func (f fake) Hints() []keyhint.Binding {
	return []keyhint.Binding{keyhint.Bind("i", "type in "+f.name)}
}

func (f fake) Update(msg tea.Msg) (ext.Section, tea.Cmd) {
	switch msg := msg.(type) {
	case readyMsg:
		f.ready = append(f.ready, msg.name)
	case ext.SelectMsg:
		f.selected = msg.Selected
	case ext.RenamedMsg:
		f.renamed = msg.Repo.Name
	case tea.PasteMsg:
		f.pasted += msg.Content
	case tea.KeyPressMsg:
		switch k := msg.String(); {
		case k == "i":
			f.typing = true
		case k == "esc" && f.typing:
			f.typing = false
		default:
			f.keys = append(f.keys, k)
		}
	}
	return f, nil
}

func (f fake) View() string {
	lines := []string{fmt.Sprintf("ready %v selected %v typing %v keys %v pasted %q renamed %q height %d",
		f.ready, f.selected, f.typing, f.keys, f.pasted, f.renamed, f.height)}
	for i := range f.lines {
		lines = append(lines, fmt.Sprintf("%s line %d", f.name, i))
	}
	return strings.Join(lines, "\n")
}

// withSections is the tab with sections, started.
func withSections(t *testing.T, sections ...ext.Section) host {
	h := newHost(t, &editor{})
	h.m = h.m.WithSections(sections)
	return drive.Run(h, h.m.Init())
}

// TestSections checks the sections are shown under their headings, between
// the repository and Delete, each told its own replies alone; that s
// selects the first, tab and shift+tab the next and previous, telling
// them, and esc and q leave them; and that a selected section has the
// other keys and what is pasted, and every key while it is typing.
func TestSections(t *testing.T) {
	h := withSections(t, fake{name: "Mail"}, fake{name: "Mirror"})
	v := view(h)
	if !strings.Contains(v, "Mail\n\nready [Mail] selected false") || !strings.Contains(v, "Mirror\n\nready [Mirror] selected false") {
		t.Fatalf("the sections:\n%s", v)
	}
	if strings.Index(v, "Visibility") > strings.Index(v, "Mail") || strings.Index(v, "Mirror") > strings.Index(v, "Delete") {
		t.Errorf("not between the repository and Delete:\n%s", v)
	}
	if hints(h) != "e edit, s plugins, D delete" {
		t.Errorf("hints %q", hints(h))
	}

	h = drive.Press(h, "s")
	if !h.m.Typing() || !strings.Contains(view(h), "Mail\n\nready [Mail] selected true") || hints(h) != "i type in Mail, tab next section, esc back" {
		t.Fatalf("s: typing %v, hints %q:\n%s", h.m.Typing(), hints(h), view(h))
	}
	h = drive.Press(h, "x", "e", "D")
	h = drive.Send(h, tea.PasteMsg{Content: "pasted"})
	if v := view(h); !strings.Contains(v, `selected true typing false keys [x e D] pasted "pasted"`) || strings.Contains(v, "to delete it") {
		t.Errorf("keys and a paste, to the section:\n%s", v)
	}
	h = drive.Press(h, "tab")
	if v := view(h); !strings.Contains(v, "Mail\n\nready [Mail] selected false") || !strings.Contains(v, "Mirror\n\nready [Mirror] selected true") {
		t.Errorf("tab:\n%s", v)
	}
	h = drive.Press(h, "shift+tab", "shift+tab")
	if v := view(h); !strings.Contains(v, "Mail\n\nready [Mail] selected false") || !strings.Contains(v, "Mirror\n\nready [Mirror] selected true") {
		t.Errorf("shift+tab twice, round:\n%s", v)
	}

	// Typing, it has every key, esc too.
	h = drive.Press(h, "i", "tab", "q", "esc")
	if v := view(h); !h.m.Typing() || !strings.Contains(v, "Mirror\n\nready [Mirror] selected true typing false keys [tab q]") {
		t.Errorf("typing, tab q esc: typing %v:\n%s", h.m.Typing(), v)
	}
	for _, k := range []string{"esc", "q"} {
		h = drive.Press(h, "s", k)
		if v := view(h); h.m.Typing() || strings.Contains(v, "selected true") {
			t.Errorf("s, %s: typing %v:\n%s", k, h.m.Typing(), v)
		}
	}
}

// TestSectionsRenamed checks the sections are told of a save, a rename
// perhaps, and that without any, s does nothing.
func TestSectionsRenamed(t *testing.T) {
	h := withSections(t, fake{name: "Mail"})
	h = drive.Press(h, "e", "tab", "enter")
	if v := view(h); !strings.Contains(v, `renamed "team-project"`) || len(h.updated) != 1 {
		t.Errorf("saved, updated %v:\n%s", h.updated, v)
	}

	h = withSections(t)
	if h = drive.Press(h, "s"); h.m.Typing() || hints(h) != "e edit, D delete" {
		t.Errorf("s with no section: typing %v, hints %q", h.m.Typing(), hints(h))
	}
}

// TestScrolls checks a tab taller than it may be shows its top, scrolls,
// and shows what takes keys: the section selected, the confirmation; and
// that a section may take what the tab shows, less its heading.
func TestScrolls(t *testing.T) {
	h := withSections(t, fake{name: "First"}, fake{name: "Second", lines: 3})
	h.m = h.m.SetSize(100, 10)
	if v := view(h); !strings.HasPrefix(v, "Repository") || len(strings.Split(v, "\n")) != 10 || !strings.Contains(hints(h), "↑/↓ scroll") {
		t.Fatalf("10 lines high, hints %q:\n%s", hints(h), v)
	}
	h = drive.Press(h, "down", "down")
	if v := view(h); strings.Contains(v, "Repository") || !strings.HasPrefix(v, "Name") {
		t.Errorf("down twice:\n%s", v)
	}
	h = drive.Press(h, "up", "up", "up")
	if !strings.HasPrefix(view(h), "Repository") {
		t.Errorf("up past the top:\n%s", view(h))
	}
	h = drive.Press(h, "s", "tab")
	if v := view(h); !strings.Contains(v, "Second\n\nready [Second] selected true") || !strings.Contains(v, "height 8") || !strings.Contains(v, "Second line 2") {
		t.Errorf("the second section selected, not shown:\n%s", v)
	}
	h = drive.Press(h, "esc", "D")
	if v := view(h); !strings.Contains(v, "to delete it, for good:") {
		t.Errorf("the confirmation, not shown:\n%s", v)
	}
	h = drive.Press(h, "esc", "e")
	if v := view(h); !strings.HasPrefix(v, "Repository") {
		t.Errorf("the form, not shown from its top:\n%s", v)
	}
}
