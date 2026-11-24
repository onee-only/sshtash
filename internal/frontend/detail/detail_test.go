// SPDX-License-Identifier: AGPL-3.0-or-later
// Copyright (C) 2026 oneee

package detail

import (
	"strings"
	"testing"

	tea "charm.land/bubbletea/v2"
	"github.com/charmbracelet/x/ansi"
	"github.com/go-git/go-billy/v6/memfs"

	"github.com/onee-only/sshtash/internal/git"
	"github.com/onee-only/sshtash/internal/metadata"
	git_util "github.com/onee-only/sshtash/tests/utils/git"
)

// newFileTreeModel builds a detail model over the FileTree fixture, sized and
// with its initial loads applied synchronously.
func newFileTreeModel(t *testing.T) Model {
	t.Helper()
	fs := memfs.New()
	if err := git_util.FileTree(fs, "repo").Err(); err != nil {
		t.Fatalf("FileTree: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	repo := metadata.Repo{
		Name:        "file-tree",
		Path:        "repo",
		Description: "a nested directory layout fixture",
	}
	m := New(repo, r, "ssh://example/file-tree")
	m.SetSize(100, 30)

	// Apply the loads Init would trigger, synchronously.
	m = run(m, m.loadRefsCmd())
	m = run(m, m.loadCommitCmd(m.ref))
	m = run(m, m.loadReadmeCmd(m.ref))
	return m
}

// run executes cmd, feeding every resulting message (flattening batches) back
// into the model, and returns the updated model. A nil cmd is a no-op.
func run(m Model, cmd tea.Cmd) Model {
	if cmd == nil {
		return m
	}
	switch msg := cmd().(type) {
	case tea.BatchMsg:
		for _, c := range msg {
			m = run(m, c)
		}
	case nil:
		// no message
	default:
		var next tea.Cmd
		m, next = m.Update(msg)
		m = run(m, next)
	}
	return m
}

// keyPress builds a KeyPressMsg for a key name used in the tests.
func keyPress(name string) tea.KeyPressMsg {
	switch name {
	case "enter":
		return tea.KeyPressMsg{Code: tea.KeyEnter}
	case "tab":
		return tea.KeyPressMsg{Code: tea.KeyTab}
	case "left":
		return tea.KeyPressMsg{Code: tea.KeyLeft}
	case "right":
		return tea.KeyPressMsg{Code: tea.KeyRight}
	default:
		r := []rune(name)[0]
		return tea.KeyPressMsg{Code: r, Text: name}
	}
}

func TestHeaderShowsNameAndDescription(t *testing.T) {
	m := newFileTreeModel(t)
	view := m.View()
	if !strings.Contains(view, "file-tree") {
		t.Error("View does not contain the repository name")
	}
	if !strings.Contains(view, "nested directory layout") {
		t.Error("View does not contain the description")
	}
}

func TestReadmeRendered(t *testing.T) {
	m := newFileTreeModel(t)
	if m.readmeRef != m.ref {
		t.Fatalf("README not loaded for ref %q (loaded for %q)", m.ref, m.readmeRef)
	}
	if !m.readmeFound {
		t.Fatal("README not found for FileTree fixture, which has README.md")
	}
	// The FileTree README is "# tree fixture"; the rendered viewport should
	// contain its heading text. Styling splits the words across ANSI spans, so
	// compare against the plain text.
	if plain := ansi.Strip(m.readme.View()); !strings.Contains(plain, "tree fixture") {
		t.Errorf("rendered README missing heading text; got:\n%s", plain)
	}
}

func TestTipCommitLoaded(t *testing.T) {
	m := newFileTreeModel(t)
	if m.tipCommit == nil {
		t.Fatal("tip commit not loaded")
	}
	if m.tipCommit.Subject != "scaffold project tree" {
		t.Errorf("tip subject = %q, want %q", m.tipCommit.Subject, "scaffold project tree")
	}
}

func TestSwitchToCodeTab(t *testing.T) {
	m := newFileTreeModel(t)

	m, cmd := m.switchTab(tabCode)
	m = run(m, cmd)

	if m.tab != tabCode {
		t.Fatalf("tab = %d, want tabCode", m.tab)
	}
	view := m.View()
	for _, want := range []string{"cmd/", "README.md"} {
		if !strings.Contains(view, want) {
			t.Errorf("Code tab view missing %q; got:\n%s", want, view)
		}
	}
}

func TestEnterDirectory(t *testing.T) {
	m := newFileTreeModel(t)
	m, cmd := m.switchTab(tabCode)
	m = run(m, cmd)

	// Move the cursor to the "internal" directory and enter it.
	idx := -1
	for i, e := range m.codeEntries {
		if e.Name == "internal" {
			idx = i
			break
		}
	}
	if idx < 0 {
		t.Fatal("internal directory not in root listing")
	}
	m.codeCursor = idx

	enter := m
	enter, cmd = enter.handleCodeKey(keyPress("enter"))
	enter = run(enter, cmd)

	if enter.codePath != "internal" {
		t.Fatalf("codePath = %q, want %q", enter.codePath, "internal")
	}
	if !strings.Contains(enter.View(), "db/") {
		t.Errorf("entered directory view missing db/; got:\n%s", enter.View())
	}

	// l enters and h leaves a directory, without switching tabs.
	viaL, cmd := m.handleKey(keyPress("l"))
	viaL = run(viaL, cmd)
	if viaL.tab != tabCode || viaL.codePath != "internal" {
		t.Fatalf("l: tab = %d, codePath = %q; want Code tab in %q", viaL.tab, viaL.codePath, "internal")
	}
	viaH, cmd := viaL.handleKey(keyPress("h"))
	viaH = run(viaH, cmd)
	if viaH.tab != tabCode || viaH.codePath != "" {
		t.Fatalf("h: tab = %d, codePath = %q; want Code tab at root", viaH.tab, viaH.codePath)
	}
}

func TestHistoryTab(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m := New(metadata.Repo{Name: "linear", Path: "repo"}, r, "")
	m.SetSize(100, 30)
	m = run(m, m.loadCommitCmd(m.ref))

	m, cmd := m.switchTab(tabHistory)
	m = run(m, cmd)

	if len(m.commits) == 0 {
		t.Fatal("history not loaded")
	}
	if !strings.Contains(m.View(), "print greeting") {
		t.Errorf("history view missing newest subject; got:\n%s", m.View())
	}
}

func TestHistoryExpandsActiveCommitBody(t *testing.T) {
	fs := memfs.New()
	if err := git_util.DetailedMessages(fs, "repo").Err(); err != nil {
		t.Fatalf("DetailedMessages: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m := New(metadata.Repo{Name: "bodies", Path: "repo"}, r, "")
	m.SetSize(100, 30)
	m = run(m, m.loadCommitCmd(m.ref))

	m, cmd := m.switchTab(tabHistory)
	m = run(m, cmd)
	if len(m.commits) == 0 {
		t.Fatal("history not loaded")
	}

	// The newest commit ("introduce a config struct") has a multi-paragraph
	// body and is under the cursor by default, so its body expands.
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "Configuration will grow into flags") {
		t.Errorf("active commit body not shown; got:\n%s", plain)
	}
	if !strings.Contains(plain, "only reserves the shape") {
		t.Errorf("active commit body truncated; got:\n%s", plain)
	}

	// Moving the cursor onto the next commit ("log a startup line", single
	// line) collapses the previous body, which now shows the "…" marker.
	m, _ = m.handleHistoryKey(keyPress("j"))
	plain = ansi.Strip(m.View())
	if strings.Contains(plain, "Configuration will grow into flags") {
		t.Errorf("body still shown after moving off the commit; got:\n%s", plain)
	}
	if !strings.Contains(plain, "…") {
		t.Errorf("collapsed multi-line commit missing the … marker; got:\n%s", plain)
	}
}

func TestHistoryPaginates(t *testing.T) {
	fs := memfs.New()
	if err := git_util.LinearHistory(fs, "repo").Err(); err != nil {
		t.Fatalf("LinearHistory: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m := New(metadata.Repo{Name: "linear", Path: "repo"}, r, "")
	m.SetSize(100, 30)
	m.pageSize = 2 // LinearHistory has 4 commits -> two pages
	m = run(m, m.loadCommitCmd(m.ref))

	m, cmd := m.switchTab(tabHistory)
	m = run(m, cmd)

	// First page: the two newest commits, with a next page available.
	if len(m.commits) != 2 {
		t.Fatalf("page 0 loaded %d commits, want 2", len(m.commits))
	}
	if m.histPage != 0 {
		t.Fatalf("histPage = %d, want 0", m.histPage)
	}
	if m.histNextStart == "" {
		t.Fatal("no next page recorded for a 4-commit, size-2 history")
	}
	// "expand readme" is page 0's second commit and is not the tip (which the
	// control row always shows), so it is a clean page-0-only marker.
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "expand readme") {
		t.Errorf("page 0 missing its commits; got:\n%s", plain)
	}

	// Page forward with l (routed through handleKey; only tab/shift+tab
	// switch tabs): the two oldest commits, no further page.
	m, cmd = m.handleKey(keyPress("l"))
	m = run(m, cmd)
	if m.tab != tabHistory {
		t.Fatalf("l switched tabs on History; tab = %d", m.tab)
	}
	if m.histPage != 1 {
		t.Fatalf("histPage = %d after next, want 1", m.histPage)
	}
	if m.histNextStart != "" {
		t.Errorf("next page recorded past the end; got %q", m.histNextStart)
	}
	plain := ansi.Strip(m.View())
	if !strings.Contains(plain, "initial commit") {
		t.Errorf("page 1 missing oldest subject; got:\n%s", plain)
	}
	if strings.Contains(plain, "expand readme") {
		t.Errorf("page 1 still shows a page-0 subject; got:\n%s", plain)
	}
	if !strings.Contains(plain, "page 2") {
		t.Errorf("page indicator missing; got:\n%s", plain)
	}

	// Paging forward again at the end is a no-op.
	before := m.histPage
	m, cmd = m.handleKey(keyPress("right"))
	m = run(m, cmd)
	if m.histPage != before {
		t.Errorf("histPage changed past the end: %d -> %d", before, m.histPage)
	}

	// Page back to the first page from its recorded start, with h.
	m, cmd = m.handleKey(keyPress("h"))
	m = run(m, cmd)
	if m.tab != tabHistory {
		t.Fatalf("h switched tabs on History; tab = %d", m.tab)
	}
	if m.histPage != 0 {
		t.Fatalf("histPage = %d after prev, want 0", m.histPage)
	}

	// The arrow keys page too.
	m, cmd = m.handleKey(keyPress("right"))
	m = run(m, cmd)
	if m.histPage != 1 {
		t.Fatalf("histPage = %d after →, want 1", m.histPage)
	}
	m, cmd = m.handleKey(keyPress("left"))
	m = run(m, cmd)
	if m.histPage != 0 {
		t.Fatalf("histPage = %d after ←, want 0", m.histPage)
	}
	if plain := ansi.Strip(m.View()); !strings.Contains(plain, "expand readme") {
		t.Errorf("returned page 0 missing its commits; got:\n%s", plain)
	}
}

func TestOnlyTabKeysSwitchTabs(t *testing.T) {
	m := newFileTreeModel(t)
	start := m.tab

	for _, k := range []string{"h", "l"} {
		m, _ = m.handleKey(keyPress(k))
		if m.tab != start {
			t.Fatalf("%q switched tabs: %d -> %d", k, start, m.tab)
		}
	}

	m, cmd := m.handleKey(keyPress("tab"))
	m = run(m, cmd)
	if m.tab == start {
		t.Fatal("tab did not switch tabs")
	}
	m, cmd = m.handleKey(tea.KeyPressMsg{Code: tea.KeyTab, Mod: tea.ModShift})
	m = run(m, cmd)
	if m.tab != start {
		t.Fatalf("shift+tab did not return to the start tab; tab = %d", m.tab)
	}
}

func TestReadmeTabHiddenWhenAbsent(t *testing.T) {
	fs := memfs.New()
	if err := git_util.MultiAuthor(fs, "repo").Err(); err != nil {
		t.Fatalf("MultiAuthor: %v", err)
	}
	r, err := git.Open(fs, "repo")
	if err != nil {
		t.Fatalf("Open: %v", err)
	}
	m := New(metadata.Repo{Name: "multi", Path: "repo"}, r, "")
	m.SetSize(100, 30)
	m = run(m, m.loadCommitCmd(m.ref))
	m = run(m, m.loadReadmeCmd(m.ref))

	if m.showReadme() {
		t.Fatal("README tab still offered for a repo with no README")
	}
	if m.tab == tabReadme {
		t.Fatalf("active tab still README; want it moved off, got %d", m.tab)
	}
	if plain := ansi.Strip(m.View()); strings.Contains(plain, "README") {
		t.Errorf("view still shows the README tab; got:\n%s", plain)
	}
}

func TestRefPickerOpens(t *testing.T) {
	m := newFileTreeModel(t)
	m, _ = m.openPicker()
	if !m.pickerOpen {
		t.Fatal("picker did not open")
	}
	view := m.View()
	if !strings.Contains(view, "Branches") {
		t.Errorf("open picker view missing Branches header; got:\n%s", view)
	}
}

func TestCopyRemoteCopiesToClipboard(t *testing.T) {
	m := newFileTreeModel(t)
	_, cmd := m.copyRemote()
	if cmd == nil {
		t.Fatal("copyRemote returned no command (expected a clipboard write)")
	}
}
