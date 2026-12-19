package main

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"

	"github.com/charmbracelet/lipgloss"
	"github.com/nathfavour/vibeauracle/sys"
)

type SidebarManager struct{}

func NewSidebarManager() *SidebarManager {
	return &SidebarManager{}
}

func (s *SidebarManager) View(width, height int, m *model) string {
	contentW := width - 4
	contentH := height - 2
	if contentW < 10 {
		contentW = 10
	}
	if contentH < 3 {
		contentH = 3
	}

	snapshot := sys.Snapshot{}
	if m.brain != nil {
		if res, _ := m.brain.GetSnapshot(); res != nil {
			if snap, ok := res.(sys.Snapshot); ok {
				snapshot = snap
			}
		}
	}

	kv := func(key, value string, color lipgloss.Color) string {
		k := lipgloss.NewStyle().Foreground(TuiMuted).Render(key)
		maxV := contentW - lipgloss.Width(k) - 1
		if maxV < 4 {
			maxV = 4
		}
		v := tuiVisibleTruncate(value, maxV)
		return k + " " + lipgloss.NewStyle().Foreground(color).Render(v)
	}

	lines := make([]string, 0, contentH)
	used := 0
	appendLine := func(line string) bool {
		if used >= contentH {
			return false
		}
		lines = append(lines, line)
		used++
		return true
	}
	appendSection := func(title string, body []string, limit int) {
		if len(body) == 0 || used+2 > contentH {
			return
		}
		if limit <= 0 || limit > len(body) {
			limit = len(body)
		}
		if used+1+limit > contentH {
			limit = contentH - used - 1
		}
		if limit <= 0 {
			return
		}
		appendLine(tuiSectionTitle(title, contentW))
		for i := 0; i < limit; i++ {
			appendLine(body[i])
		}
	}

	// MACHINE: live runtime state and system pulse.
	phase := m.machinePhase()
	phaseColor := tuiPhaseColor(phase)
	phaseLine := lipgloss.NewStyle().Foreground(phaseColor).Bold(true).Render("● " + phase)
	if m.agentState.Active || m.agentState.Turn > 0 {
		phaseLine += "  " + subtleStyle.Render(fmt.Sprintf("turn %d", m.agentState.Turn))
	}
	machine := []string{phaseLine}
	toolStats := fmt.Sprintf("tools %d · errors %d", m.agentState.ToolCalls, m.agentState.ToolErrors)
	if len(m.agentState.FilesChanged) > 0 {
		toolStats += fmt.Sprintf(" · files %d", len(m.agentState.FilesChanged))
	}
	machine = append(machine, kv("runtime", toolStats, TuiText))
	if m.brain != nil {
		cfg := m.brain.Config().(*sys.Config)
		provider := cfg.Model.Provider
		if provider == "" {
			provider = "auto"
		}
		modelName := shortenModelName(cfg.Model.Name)
		if modelName == "" {
			modelName = "no model"
		}
		machine = append(machine, kv("model", provider+"/"+modelName, TuiAssistant))
		agentMode := cfg.Agent.Mode
		if agentMode == "" {
			agentMode = "vibe"
		}
		machine = append(machine, kv("agent", agentMode, TuiViolet))
	}
	workDir := snapshot.WorkingDir
	if workDir == "" {
		workDir = m.currentPath
	}
	if workDir != "" {
		key := lipgloss.NewStyle().Foreground(TuiMuted).Render("cwd")
		maxV := contentW - lipgloss.Width(key) - 1
		if maxV < 4 {
			maxV = 4
		}
		machine = append(machine, key+" "+lipgloss.NewStyle().Foreground(TuiText).Render(tuiTruncateLeft(workDir, maxV)))
	}
	meterWidth := contentW - 14
	if meterWidth < 4 {
		meterWidth = 4
	}
	if meterWidth > 18 {
		meterWidth = 18
	}
	machine = append(machine,
		tuiMeter("cpu", snapshot.CPUUsage, meterWidth, TuiAccent),
		tuiMeter("mem", snapshot.MemoryUsage, meterWidth, TuiViolet),
	)
	appendSection("machine", machine, 8)

	// ACTIVITY: latest agent/tool signals.
	if len(m.machineLog) > 0 && used+2 < contentH {
		limit := 4
		if remaining := contentH - used - 1; remaining < limit {
			limit = remaining
		}
		if limit > 0 {
			activity := make([]string, 0, limit)
			for i := len(m.machineLog) - 1; i >= 0 && len(activity) < limit; i-- {
				ev := m.machineLog[i]
				dot := lipgloss.NewStyle().Foreground(tuiStepColor(ev.Step)).Render("●")
				msg := tuiVisibleTruncate(ev.Message, contentW-2)
				activity = append(activity, dot+" "+lipgloss.NewStyle().Foreground(TuiText).Render(msg))
			}
			appendSection("activity", activity, limit)
		}
	}

	// CHANGED: artifacts touched by the current agent run.
	if files := m.agentState.FilesChanged; len(files) > 0 && used+2 < contentH {
		changed := make([]string, 0, 3)
		for i, f := range files {
			if i >= 3 {
				break
			}
			changed = append(changed, lipgloss.NewStyle().Foreground(TuiViolet).Render("› ")+
				lipgloss.NewStyle().Foreground(TuiText).Render(tuiVisibleTruncate(f, contentW-2)))
		}
		appendSection("changed", changed, 3)
	}

	// TASKS: pending items from project TODO files.
	if used+2 < contentH {
		tasks := pendingTasks(workDir)
		if len(tasks) > 0 {
			taskLines := make([]string, 0, 3)
			for i, task := range tasks {
				if i >= 3 {
					break
				}
				taskLines = append(taskLines, lipgloss.NewStyle().Foreground(TuiWarning).Render("○ ")+
					lipgloss.NewStyle().Foreground(TuiText).Render(tuiVisibleTruncate(task, contentW-2)))
			}
			appendSection("tasks", taskLines, 3)
		}
	}

	// WORKSPACE: file tree or open file preview fills the remaining height.
	remaining := contentH - used
	if remaining >= 2 && (len(m.treeEntries) > 0 || m.isFileOpen) {
		wsH := remaining - 1
		m.perusalVp.Width = contentW
		m.perusalVp.Height = wsH
		if total := m.perusalVp.TotalLineCount(); total <= wsH {
			if m.perusalVp.YOffset != 0 {
				m.perusalVp.SetYOffset(0)
			}
		} else if m.perusalVp.YOffset > total-wsH {
			m.perusalVp.SetYOffset(total - wsH)
		}
		appendLine(tuiSectionTitle("workspace", contentW))
		wsView := m.perusalVp.View()
		for _, l := range strings.Split(wsView, "\n") {
			if used >= contentH {
				break
			}
			appendLine(l)
		}
	}

	if len(lines) == 0 {
		lines = append(lines, subtleStyle.Render("machine idle"))
	}

	return tuiPanelStyle(m.focus == focusTree).
		Width(contentW + 2).
		Height(contentH).
		Render(strings.Join(lines, "\n"))
}

func pendingTasks(dir string) []string {
	if dir == "" {
		dir, _ = os.Getwd()
	}
	var tasks []string
	for _, name := range []string{"TODO.md", "TODO", "VIBES.md", "TODO.prod.md"} {
		data, err := os.ReadFile(filepath.Join(dir, name))
		if err != nil {
			continue
		}
		for _, line := range strings.Split(string(data), "\n") {
			line = strings.TrimSpace(line)
			if !strings.Contains(line, "[ ]") {
				continue
			}
			task := strings.TrimSpace(strings.TrimPrefix(line, "- [ ]"))
			task = strings.TrimSpace(strings.TrimPrefix(task, "* [ ]"))
			task = strings.ReplaceAll(task, "**", "")
			if task != "" {
				tasks = append(tasks, task)
			}
		}
	}
	return tasks
}
