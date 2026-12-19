package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nathfavour/vibeauracle/brain"
)

func TestSuggestionLayoutReservesHeight(t *testing.T) {
	ta := textarea.New()
	ta.SetHeight(3)
	m := &model{
		width:       120,
		height:      36,
		textarea:    ta,
		showTree:    true,
		perusalVp:   viewport.New(32, 10),
		sidebar:     NewSidebarManager(),
		agentState:  brain.AgentState{Active: true, Phase: "thinking", Turn: 3},
		machineLog:  []StatusEvent{{Step: "exec", Message: "running tool"}},
		currentPath: t.TempDir(),
	}

	_, sidebarW, baseMain := m.layoutMetrics()
	if sidebarW != 36 {
		t.Fatalf("sidebar width = %d, want 36", sidebarW)
	}
	if baseMain != 29 {
		t.Fatalf("base main height = %d, want 29", baseMain)
	}

	m.suggestions = []string{"/agent", "/auracle", "/auth"}
	if got := m.suggestionHeight(); got != 5 {
		t.Fatalf("suggestion height = %d, want 5", got)
	}
	_, _, withSuggestions := m.layoutMetrics()
	if withSuggestions != baseMain-5 {
		t.Fatalf("main height with suggestions = %d, want %d", withSuggestions, baseMain-5)
	}
}

func TestSidebarFitsOuterPanelBounds(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, "TODO.md"), []byte("- [ ] finish the machine sidebar\n- [x] done item\n"), 0644); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	ta := textarea.New()
	ta.SetHeight(3)
	vp := viewport.New(32, 20)
	m := &model{
		width:       120,
		height:      36,
		textarea:    ta,
		showTree:    true,
		perusalVp:   vp,
		sidebar:     NewSidebarManager(),
		currentPath: dir,
		treeEntries: entries,
		focus:       focusTree,
		agentState: brain.AgentState{
			Active:       true,
			Phase:        "executing",
			Turn:         4,
			ToolCalls:    7,
			FilesChanged: []string{"cmd/vibeaura/tui_theme.go", "cmd/vibeaura/sidebar.go"},
		},
		machineLog: []StatusEvent{
			{Step: "exec", Message: "sys_read_file -> ok"},
			{Step: "response", Message: "Working on the sidebar layout"},
		},
	}
	m.updatePerusalContent()

	out := m.sidebar.View(36, 29, m)
	if h := lipgloss.Height(out); h > 29 {
		t.Fatalf("sidebar height = %d, want <= 29\n%s", h, stripANSI(out))
	}
	if w := lipgloss.Width(out); w > 36 {
		t.Fatalf("sidebar width = %d, want <= 36", w)
	}
	plain := stripANSI(out)
	for _, want := range []string{"MACHINE", "executing", "turn 4", "ACTIVITY", "sys_read_file", "CHANGED", "tui_theme.go", "TASKS", "finish the machine sidebar", "WORKSPACE"} {
		if !strings.Contains(plain, want) {
			t.Fatalf("sidebar missing %q:\n%s", want, plain)
		}
	}
}

func TestBannerRecognizesLegacyAndModern(t *testing.T) {
	modern := buildBanner(80)
	if !isBannerMessage(modern) {
		t.Fatalf("modern banner not detected")
	}
	if strings.Contains(stripANSI(modern), "_(_) |__") {
		t.Fatalf("banner should not contain legacy ASCII art")
	}
	if !isBannerMessage("old _(_) |__ banner") {
		t.Fatalf("legacy banner not detected")
	}
}

func TestFilePreviewEditFlow(t *testing.T) {
	dir := t.TempDir()
	file := filepath.Join(dir, "alpha.txt")
	if err := os.WriteFile(file, []byte("hello\nworld\n"), 0644); err != nil {
		t.Fatal(err)
	}
	entries, err := os.ReadDir(dir)
	if err != nil {
		t.Fatal(err)
	}
	ta := textarea.New()
	ta.SetHeight(3)
	ea := textarea.New()
	ea.SetWidth(40)
	ea.SetHeight(10)
	m := &model{
		width:       120,
		height:      36,
		textarea:    ta,
		editArea:    ea,
		perusalVp:   viewport.New(32, 10),
		sidebar:     NewSidebarManager(),
		currentPath: dir,
		treeEntries: entries,
		focus:       focusTree,
	}
	for i, e := range entries {
		if e.Name() == "alpha.txt" {
			m.treeCursor = i
		}
	}

	if _, _ = m.handlePerusalKey(tea.KeyMsg{Type: tea.KeyEnter}); !m.isFileOpen || m.currentPath != file {
		t.Fatalf("enter did not open file: open=%v path=%q", m.isFileOpen, m.currentPath)
	}
	if _, _ = m.handlePerusalKey(tea.KeyMsg{Type: tea.KeyEnter}); m.currentPath != file || !m.isFileOpen {
		t.Fatalf("enter while file open reused stale tree entries: open=%v path=%q", m.isFileOpen, m.currentPath)
	}
	if _, _ = m.handlePerusalKey(tea.KeyMsg{Type: tea.KeyRunes, Runes: []rune("i")}); m.focus != focusEdit {
		t.Fatalf("i did not enter edit mode: focus=%v", m.focus)
	}
	if body := stripANSI(m.panelBody()); !strings.Contains(body, "hello") || !strings.Contains(body, "world") {
		t.Fatalf("edit panel did not render file content: %q", body)
	}

	m.editArea.SetValue("changed\n")
	if _, _ = m.handleEditKey(tea.KeyMsg{Type: tea.KeyCtrlS}); m.focus != focusTree || !m.isFileOpen {
		t.Fatalf("save did not return to tree: focus=%v open=%v", m.focus, m.isFileOpen)
	}
	if data, err := os.ReadFile(file); err != nil || string(data) != "changed\n" {
		t.Fatalf("saved content = %q, err = %v", data, err)
	}

	m.Update(tea.KeyMsg{Type: tea.KeyEsc})
	if m.isFileOpen || m.currentPath != dir {
		t.Fatalf("esc did not close preview: open=%v path=%q", m.isFileOpen, m.currentPath)
	}
}
