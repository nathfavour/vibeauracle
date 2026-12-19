package main

import (
	"fmt"
	"path/filepath"
	"regexp"
	"strings"
	"time"

	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/nathfavour/vibeauracle/brain"
	"github.com/nathfavour/vibeauracle/sys"
)

const (
	tuiHeaderHeight = 1
	tuiFooterHeight = 1
)

func buildBanner(width int) string {
	if width <= 0 {
		width = 60
	}
	line1 := lipgloss.NewStyle().Foreground(TuiAccent).Bold(true).Render("◆ agentic engineering machine")
	line2 := subtleStyle.Render("› describe work · / commands · # files")
	if width < 36 {
		line2 = subtleStyle.Render("› / commands · # files")
	}
	return line1 + "\n" + line2
}

func isBannerMessage(msg string) bool {
	return strings.Contains(msg, "agentic engineering machine") ||
		strings.Contains(msg, "System-Intimate") ||
		strings.Contains(msg, "_(_) |__")
}

func ensureBanner(messages *[]string, banner string) {
	if messages == nil {
		return
	}
	if len(*messages) == 0 {
		*messages = append(*messages, banner)
		return
	}
	if isBannerMessage((*messages)[0]) {
		(*messages)[0] = banner
		return
	}
	*messages = append([]string{banner}, *messages...)
}

func stripANSI(str string) string {
	const ansi = "[\u001B\u009B][[()#;?]*(?:[0-9]{1,4}(?:;[0-9]{0,4})*)?[0-9A-ORZcf-nqry=><]"
	re := regexp.MustCompile(ansi)
	return re.ReplaceAllString(str, "")
}

func shortenModelName(name string) string {
	return brain.ShortenModelName(name)
}

func waitForUpdateTick() tea.Cmd {
	return tea.Tick(30*time.Minute, func(t time.Time) tea.Msg {
		return checkUpdateTickMsg(t)
	})
}

func recordTick() tea.Cmd {
	return tea.Tick(time.Millisecond*41, func(t time.Time) tea.Msg {
		return recordTickMsg(t)
	})
}

func waitForStatus() tea.Cmd {
	return func() tea.Msg {
		return statusMsg(<-StatusStream)
	}
}

func (m *model) sidebarWidthFor(width int) int {
	if !m.showTree || width < 76 {
		return 0
	}
	if width < 110 {
		return 30
	}
	return 36
}

func (m *model) suggestionLimit() int {
	limit := 9
	if m.height > 0 && m.height < 30 {
		limit = 5
	}
	if m.height > 0 && m.height < 20 {
		limit = 3
	}
	return limit
}

func (m *model) suggestionHeight() int {
	if len(m.suggestions) == 0 {
		return 0
	}
	items := len(m.suggestions)
	if limit := m.suggestionLimit(); items > limit {
		items = limit
	}
	rows := items + 2 // border
	if m.isFilteringModels {
		rows += 2 // filter row + rule
		if len(m.allModelDiscoveries) == 0 {
			rows++
		}
	}
	return rows
}

func (m *model) layoutMetrics() (chatWidth, sidebarWidth, mainHeight int) {
	height := m.height
	if height <= 0 {
		height = 24
	}
	mainHeight = height - tuiHeaderHeight - (m.textarea.Height() + 2) - tuiFooterHeight - m.suggestionHeight()
	if mainHeight < 5 {
		mainHeight = 5
	}
	sidebarWidth = m.sidebarWidthFor(m.width)
	chatWidth = m.width - sidebarWidth
	if chatWidth < 24 {
		chatWidth = m.width
		sidebarWidth = 0
	}
	return chatWidth, sidebarWidth, mainHeight
}

func (m *model) applyLayout() {
	if m.width <= 0 || m.height <= 0 {
		return
	}
	oldPerusalWidth := m.perusalVp.Width
	chatWidth, sidebarWidth, mainHeight := m.layoutMetrics()
	viewportWidth := chatWidth - 4
	if viewportWidth < 10 {
		viewportWidth = 10
	}
	viewportHeight := mainHeight - 2
	if viewportHeight < 3 {
		viewportHeight = 3
	}
	m.viewport.Width = viewportWidth
	m.viewport.Height = viewportHeight
	if sidebarWidth > 0 {
		sideContent := sidebarWidth - 4
		if sideContent < 10 {
			sideContent = 10
		}
		m.perusalVp.Width = sideContent
		m.perusalVp.Height = viewportHeight
	} else {
		m.perusalVp.Width = 30
		m.perusalVp.Height = viewportHeight
	}
	m.editArea.SetWidth(viewportWidth)
	m.editArea.SetHeight(viewportHeight)
	composerWidth := m.width - 4
	if composerWidth < 12 {
		composerWidth = 12
	}
	m.textarea.SetWidth(composerWidth)
	if m.perusalVp.Width != oldPerusalWidth {
		m.updatePerusalContent()
	}
}

func (m *model) messageTextWidth() int {
	w := m.viewport.Width - 3
	if w < 10 {
		w = 10
	}
	return w
}

func (m *model) machinePhase() string {
	if m.isStreaming {
		return "streaming"
	}
	if m.agentState.Phase != "" && (m.agentState.Active || m.isThinking) {
		return m.agentState.Phase
	}
	if m.isThinking {
		return "thinking"
	}
	if m.agentState.Phase != "" {
		return m.agentState.Phase
	}
	return "idle"
}

func fitRight(left, right string, width int) string {
	if width <= 0 {
		return left
	}
	if right == "" {
		return left
	}
	gap := width - lipgloss.Width(left) - lipgloss.Width(right) - 1
	if gap < 1 {
		return left
	}
	return left + strings.Repeat(" ", gap) + right
}

func (m *model) renderHeader() string {
	cfg := m.brain.Config().(*sys.Config)
	left := tuiBadge("VA", TuiBg, TuiAccentDeep) + " " +
		titleStyle.Render("vibeauracle") + " " + subtleStyle.Render("v"+Version)
	if m.isManaged {
		left += " " + tuiBadge("managed", TuiText, TuiSurfaceAlt)
	}

	phase := m.machinePhase()
	phaseChip := lipgloss.NewStyle().Foreground(tuiPhaseColor(phase)).Bold(true).Render("● " + phase)

	provider := cfg.Model.Provider
	if provider == "" {
		provider = "auto"
	}
	modelName := shortenModelName(cfg.Model.Name)
	if modelName == "" {
		modelName = "no model"
	}
	agentMode := cfg.Agent.Mode
	if agentMode == "" {
		agentMode = "vibe"
	}
	right := strings.Join([]string{
		subtleStyle.Render("provider ") + lipgloss.NewStyle().Foreground(TuiText).Render(provider),
		subtleStyle.Render("model ") + lipgloss.NewStyle().Foreground(TuiAssistant).Render(modelName),
		subtleStyle.Render("agent ") + lipgloss.NewStyle().Foreground(TuiViolet).Render(agentMode),
		phaseChip,
	}, subtleStyle.Render("  ·  "))

	if line := fitRight(left, right, m.width); line != left {
		return line
	}
	compact := strings.Join([]string{
		lipgloss.NewStyle().Foreground(TuiAssistant).Render(provider + "/" + modelName),
		lipgloss.NewStyle().Foreground(TuiViolet).Render(agentMode),
		phaseChip,
	}, subtleStyle.Render(" · "))
	if line := fitRight(left, compact, m.width); line != left {
		return line
	}
	return fitRight(left, phaseChip, m.width)
}

func (m *model) renderFooter() string {
	var left string
	switch {
	case m.focus == focusEdit:
		left = tuiBadge("EDIT", TuiBg, TuiWarning) + " " + subtleStyle.Render(filepath.Base(m.currentPath)+" · ctrl+s save · esc cancel")
	case m.isAuracleMode:
		left = auracleStyle.Render(" auracle ") + " " + subtleStyle.Render("autonomous run · ctrl+y stop")
	case m.isRecording:
		left = tuiBadge("REC", TuiText, TuiError) + " " + subtleStyle.Render(fmt.Sprintf("recording · %d frames · /record stop", len(m.recordedFrames)))
	case m.isEncoding:
		pct := 0
		if m.encodingTotal > 0 {
			pct = (m.encodingCurrent * 100) / m.encodingTotal
		}
		left = tuiBadge("ENCODE", TuiBg, TuiViolet) + " " + subtleStyle.Render(fmt.Sprintf("%d/%d frames · %d%%", m.encodingCurrent, m.encodingTotal, pct))
	case m.isThinking || m.isStreaming:
		phase := m.machinePhase()
		step := m.lastStatus.Step
		msg := m.lastStatus.Message
		if m.isStreaming {
			step = "streaming"
			msg = "receiving response"
		}
		if step == "" {
			step = phase
		}
		left = lipgloss.NewStyle().Foreground(tuiPhaseColor(phase)).Bold(true).Render("● "+strings.ToUpper(step)) +
			" " + subtleStyle.Render(tuiTruncate(msg, 56))
	default:
		left = subtleStyle.Render("tab focus · ctrl+y auracle · /help commands")
	}

	right := ""
	if m.lastUsage.TotalTokens > 0 {
		right = subtleStyle.Render(fmt.Sprintf("tokens %d · in %d · out %d",
			m.lastUsage.TotalTokens, m.lastUsage.InputTokens, m.lastUsage.OutputTokens))
		if m.lastUsage.Cost > 0 {
			right += subtleStyle.Render(fmt.Sprintf(" · $%.4f", m.lastUsage.Cost))
		}
	}
	return fitRight(left, right, m.width)
}

func tuiComposerStyle(focused bool) lipgloss.Style {
	border := TuiBorder
	if focused {
		border = TuiBorderFocus
	}
	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(border).
		Padding(0, 1)
}

func (m *model) updateViewport() {
	var full strings.Builder
	full.WriteString(m.historyRendered)

	if m.activeBlock != "" {
		if full.Len() > 0 {
			full.WriteString("\n\n")
		}
		full.WriteString(m.activeBlock)
	}

	if m.lastStreamContent != "" {
		if full.Len() > 0 {
			full.WriteString("\n\n")
		}
		full.WriteString(m.lastStreamContent)
	}

	m.viewport.SetContent(full.String())
	if !m.isThinking || m.viewport.AtBottom() {
		m.viewport.GotoBottom()
	}
}

func (m *model) styleMessage(v string) string {
	if strings.TrimSpace(v) == "" {
		return ""
	}
	if strings.Contains(v, "\n") {
		return v
	}

	parts := strings.Split(v, " ")
	for i, p := range parts {
		if strings.HasPrefix(p, "/") {
			isKnown := false
			for _, c := range allCommands {
				if c == p {
					isKnown = true
					break
				}
			}
			if !isKnown {
				for _, subs := range subCommands {
					for _, s := range subs {
						if s == p {
							isKnown = true
							break
						}
					}
					if isKnown {
						break
					}
				}
			}
			if isKnown {
				parts[i] = systemStyle.Render(p)
			} else {
				parts[i] = errorStyle.Render(p)
			}
		} else if strings.HasPrefix(p, "#") {
			parts[i] = tagStyle.Render(p)
		}
	}
	return strings.Join(parts, " ")
}

func (m *model) renderMessages() string {
	width := m.messageTextWidth()
	m.md.SetWidth(width)

	if m.lastViewportWidth != m.viewport.Width {
		var sb strings.Builder
		for i, msg := range m.messages {
			sb.WriteString(m.renderSingleMessage(msg))
			if i < len(m.messages)-1 {
				sb.WriteString("\n\n")
			}
		}
		m.historyRendered = sb.String()
		m.lastViewportWidth = m.viewport.Width
		m.lastMessageCount = len(m.messages)
	}

	if len(m.messages) > m.lastMessageCount {
		var sb strings.Builder
		sb.WriteString(m.historyRendered)
		for i := m.lastMessageCount; i < len(m.messages); i++ {
			if sb.Len() > 0 {
				sb.WriteString("\n\n")
			}
			sb.WriteString(m.renderSingleMessage(m.messages[i]))
		}
		m.historyRendered = sb.String()
		m.lastMessageCount = len(m.messages)
	}

	return m.historyRendered
}

func messageBodyStyle(color lipgloss.Color) lipgloss.Style {
	return lipgloss.NewStyle().
		Border(lipgloss.NormalBorder(), false, false, false, true).
		BorderForeground(color).
		PaddingLeft(1)
}

func (m *model) renderSingleMessage(raw string) string {
	width := m.messageTextWidth()

	if strings.HasPrefix(raw, "BLOCK:") {
		return lipgloss.NewStyle().Width(m.viewport.Width).Render(strings.TrimPrefix(raw, "BLOCK:"))
	}

	userPrefix := userStyle.Render("User ")
	if strings.HasPrefix(raw, userPrefix) {
		inner := strings.TrimPrefix(raw, userPrefix)
		body := lipgloss.NewStyle().Foreground(TuiText).Render(inner)
		return lipgloss.NewStyle().Foreground(TuiUser).Bold(true).Render("you") + "\n" +
			messageBodyStyle(TuiUser).Render(body)
	}
	if strings.HasPrefix(stripANSI(raw), "User ") {
		inner := strings.TrimSpace(strings.TrimPrefix(stripANSI(raw), "User "))
		body := lipgloss.NewStyle().Foreground(TuiText).Render(inner)
		return lipgloss.NewStyle().Foreground(TuiUser).Bold(true).Render("you") + "\n" +
			messageBodyStyle(TuiUser).Render(body)
	}

	aiPrefix := aiStyle.Render("Auracle: ")
	if strings.HasPrefix(raw, aiPrefix) {
		inner := strings.TrimPrefix(raw, aiPrefix)
		if strings.HasSuffix(inner, subtleStyle.Render("▌")) {
			return messageBodyStyle(TuiAssistant).Render(raw)
		}
		body := m.md.Render(inner, width)
		return lipgloss.NewStyle().Foreground(TuiAssistant).Bold(true).Render("◆ auracle") + "\n" +
			messageBodyStyle(TuiAssistant).Render(body)
	}
	if strings.HasPrefix(stripANSI(raw), "Auracle: ") {
		inner := strings.TrimSpace(strings.TrimPrefix(stripANSI(raw), "Auracle: "))
		body := m.md.Render(inner, width)
		return lipgloss.NewStyle().Foreground(TuiAssistant).Bold(true).Render("◆ auracle") + "\n" +
			messageBodyStyle(TuiAssistant).Render(body)
	}

	return lipgloss.NewStyle().Width(m.viewport.Width).Render(raw)
}

func (m *model) renderActivityBlock(ev StatusEvent) string {
	step := ev.Step
	if step == "" {
		step = "activity"
	}
	color := tuiStepColor(step)
	header := lipgloss.NewStyle().Foreground(color).Bold(true).Render("▸ "+strings.ToUpper(step)) +
		" " + subtleStyle.Render(tuiTruncate(ev.Message, 90))

	body := ev.Message
	if ev.Extra != "" {
		switch {
		case strings.HasPrefix(ev.Extra, "cmd:"):
			cmd := strings.TrimPrefix(ev.Extra, "cmd:")
			body += "\n" + lipgloss.NewStyle().Foreground(TuiSuccess).Render("$ "+cmd)
		case strings.HasPrefix(ev.Extra, "file:"):
			parts := strings.SplitN(strings.TrimPrefix(ev.Extra, "file:"), "\n", 2)
			if len(parts) == 2 {
				body += fmt.Sprintf("\n%s\n```\n%s\n```",
					lipgloss.NewStyle().Foreground(TuiAccent).Bold(true).Render(parts[0]), parts[1])
			}
		case strings.HasPrefix(ev.Extra, "patch:"):
			parts := strings.SplitN(strings.TrimPrefix(ev.Extra, "patch:"), "\n", 2)
			if len(parts) == 2 {
				body += fmt.Sprintf("\n%s\n```diff\n%s\n```",
					lipgloss.NewStyle().Foreground(TuiViolet).Bold(true).Render(parts[0]), parts[1])
			}
		}
	}
	return header + "\n" + messageBodyStyle(color).Render(body)
}

func (m *model) renderStreamBlock(content string) string {
	body := m.styleMessage(content) + subtleStyle.Render("▌")
	return lipgloss.NewStyle().Foreground(TuiAssistant).Bold(true).Render("◆ auracle") + "\n" +
		messageBodyStyle(TuiAssistant).Render(body)
}

func (m *model) panelBody() string {
	if m.focus == focusEdit {
		return m.editArea.View()
	}
	return m.viewport.View()
}

func (m *model) View() string {
	if m.width <= 0 || m.height <= 0 {
		return ""
	}
	header := m.renderHeader()

	chatPanelWidth := m.viewport.Width + 4
	mainHeight := m.viewport.Height + 2

	chatPanel := tuiPanelStyle(m.focus == focusConvo || m.focus == focusEdit).
		Width(chatPanelWidth - 2).
		Height(mainHeight - 2).
		Render(m.panelBody())

	mainContent := chatPanel
	if sidebarWidth := m.width - chatPanelWidth; sidebarWidth >= 24 && m.showTree {
		sidebarView := m.sidebar.View(sidebarWidth, mainHeight, m)
		mainContent = lipgloss.JoinHorizontal(lipgloss.Top, chatPanel, sidebarView)
	}

	composerWidth := m.width - 4
	if composerWidth < 12 {
		composerWidth = 12
	}
	composer := tuiComposerStyle(m.focus == focusInput).
		Width(m.width - 2).
		Height(m.textarea.Height()).
		Render(m.textarea.View())

	footer := m.renderFooter()

	suggs := ""
	if !m.isCapturing {
		suggs = m.renderSuggestions()
	}
	parts := []string{header, mainContent}
	if suggs != "" {
		parts = append(parts, suggs)
	}
	parts = append(parts, composer, footer)
	return strings.Join(parts, "\n")
}

func (m *model) renderSuggestions() string {
	if len(m.suggestions) == 0 {
		return ""
	}
	maxItems := m.suggestionLimit()
	items := m.suggestions
	if len(items) > maxItems {
		items = items[:maxItems]
	}

	innerWidth := m.width - 8
	if innerWidth > 52 {
		innerWidth = 52
	}
	if innerWidth < 20 {
		innerWidth = 20
	}

	var rows []string
	if m.isFilteringModels {
		filterHeader := lipgloss.NewStyle().Foreground(TuiAccent).Bold(true).
			Render("filter: " + m.suggestionFilter + "█")
		rows = append(rows, lipgloss.NewStyle().Width(innerWidth).Render(filterHeader))
		rows = append(rows, lipgloss.NewStyle().Foreground(TuiBorder).
			Render(strings.Repeat("─", innerWidth)))
		if len(m.allModelDiscoveries) == 0 {
			rows = append(rows, lipgloss.NewStyle().Width(innerWidth).
				Foreground(TuiMuted).Render("  discovering models..."))
		}
	}

	for i, s := range items {
		selected := i == m.suggestionIdx

		name := filepath.Base(s)
		meta := filepath.Dir(s)
		if strings.Contains(s, "|") && m.isFilteringModels {
			parts := strings.SplitN(s, "|", 2)
			meta = parts[0]
			name = shortenModelName(parts[1])
		} else if m.triggerChar == "/" {
			name = s
			meta = ""
		} else if meta == "." {
			meta = ""
		}

		maxName := innerWidth - 4
		if maxName < 8 {
			maxName = 8
		}
		name = tuiVisibleTruncate(name, maxName)
		meta = tuiVisibleTruncate(meta, innerWidth/3)

		spacing := innerWidth - lipgloss.Width(name) - lipgloss.Width(meta) - 2
		if spacing < 1 {
			spacing = 1
		}
		row := " " + name + strings.Repeat(" ", spacing) + meta + " "
		if lipgloss.Width(row) > innerWidth {
			row = tuiVisibleTruncate(row, innerWidth)
		}

		style := suggestionStyle
		if selected {
			style = lipgloss.NewStyle().Foreground(TuiBg).Background(TuiAccentDeep).Bold(true)
		} else if i%2 != 0 {
			style = lipgloss.NewStyle().Foreground(TuiText).Background(TuiBg)
		}
		rows = append(rows, style.Width(innerWidth).Render(row))
	}

	return lipgloss.NewStyle().
		Border(lipgloss.RoundedBorder()).
		BorderForeground(TuiBorderFocus).
		Padding(0, 1).
		Render(strings.Join(rows, "\n"))
}

func (m *model) handleInterventionKey(msg tea.KeyMsg) (tea.Model, tea.Cmd) {
	if m.pendingIntervention == nil {
		return m, nil
	}

	switch msg.String() {
	case "up", "k":
		m.pendingIntervention.selected--
		if m.pendingIntervention.selected < 0 {
			m.pendingIntervention.selected = len(m.pendingIntervention.choices) - 1
		}
		m.updateInterventionDisplay()
		return m, nil

	case "down", "j":
		m.pendingIntervention.selected++
		if m.pendingIntervention.selected >= len(m.pendingIntervention.choices) {
			m.pendingIntervention.selected = 0
		}
		m.updateInterventionDisplay()
		return m, nil

	case "enter":
		choice := m.pendingIntervention.choices[m.pendingIntervention.selected]
		resumeFn := m.pendingIntervention.resume
		m.pendingIntervention = nil

		if len(m.messages) > 0 {
			m.messages = m.messages[:len(m.messages)-1]
		}
		m.messages = append(m.messages, subtleStyle.Render("→ "+choice))

		m.isThinking = true
		return m, tea.Batch(m.asyncRender(), m.resumeIntervention(resumeFn, choice))

	case "esc":
		m.pendingIntervention = nil
		if len(m.messages) > 0 {
			m.messages = m.messages[:len(m.messages)-1]
		}
		m.messages = append(m.messages, subtleStyle.Render("→ action cancelled"))
		return m, m.asyncRender()
	}

	return m, nil
}

func (m *model) updateInterventionDisplay() {
	if len(m.messages) > 0 {
		m.messages[len(m.messages)-1] = m.renderInterventionSelector()
		m.updateViewport()
	}
}

func (m *model) renderInterventionSelector() string {
	if m.pendingIntervention == nil {
		return ""
	}

	var lines []string
	lines = append(lines, interventionTitleStyle.Render("◆ "+m.pendingIntervention.title))
	lines = append(lines, subtleStyle.Render("↑/↓ navigate · enter confirm · esc cancel"))
	lines = append(lines, "")
	for i, choice := range m.pendingIntervention.choices {
		prefix := "  "
		style := interventionChoiceStyle
		if i == m.pendingIntervention.selected {
			prefix = "▸ "
			style = interventionSelectedStyle
		}
		lines = append(lines, style.Render(prefix+choice))
	}
	return interventionBoxStyle.Render(strings.Join(lines, "\n"))
}

func (m *model) asyncRender() tea.Cmd {
	return m.asyncRenderWithPos(m.viewport.AtTop(), m.viewport.AtBottom(), m.viewport.YOffset)
}

func (m *model) asyncRenderWithPos(wasAtTop, wasAtBottom bool, prevOffset int) tea.Cmd {
	return func() tea.Msg {
		content := m.renderMessages()
		return layoutMsg{
			content:     content,
			wasAtBottom: wasAtBottom,
			wasAtTop:    wasAtTop,
			prevOffset:  prevOffset,
		}
	}
}
