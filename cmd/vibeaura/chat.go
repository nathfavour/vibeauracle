package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"strings"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	tea "github.com/charmbracelet/bubbletea"
	"github.com/charmbracelet/lipgloss"
	"github.com/google/uuid"
	"github.com/nathfavour/vibeauracle/brain"
	vmodel "github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/reactor"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/nathfavour/vibeauracle/tooling"
)

func initialModel(b *brain.Brain) *model {
	// Initialize native clipboard
	_ = initClipboard()

	ta := textarea.New()
	ta.Placeholder = "Ask anything, or type / for commands..."
	ta.Focus()
	ta.Prompt = "│ "
	ta.CharLimit = 5000
	ta.SetWidth(60)
	ta.SetHeight(3)
	ta.ShowLineNumbers = false
	ta.FocusedStyle.CursorLine = lipgloss.NewStyle()
	ta.FocusedStyle.Prompt = lipgloss.NewStyle().Foreground(TuiAccentDeep).Bold(true).SetString("› ")
	ta.FocusedStyle.Text = lipgloss.NewStyle().Foreground(TuiText)

	ea := textarea.New()
	ea.Placeholder = "Edit file... (Esc to cancel, Ctrl+S to save)"
	ea.ShowLineNumbers = true
	ea.Prompt = ""
	ea.SetWidth(60)
	ea.SetHeight(20)
	styleEditor := func(st textarea.Style) textarea.Style {
		st.Base = lipgloss.NewStyle().Foreground(TuiText)
		st.Text = lipgloss.NewStyle().Foreground(TuiText)
		st.CursorLine = lipgloss.NewStyle().Background(TuiSurface)
		st.CursorLineNumber = lipgloss.NewStyle().Foreground(TuiAccentDeep).Bold(true)
		st.LineNumber = lipgloss.NewStyle().Foreground(TuiFaint)
		st.Placeholder = lipgloss.NewStyle().Foreground(TuiMuted)
		st.Prompt = lipgloss.NewStyle()
		st.EndOfBuffer = lipgloss.NewStyle().Foreground(TuiFaint)
		return st
	}
	ea.FocusedStyle = styleEditor(ea.FocusedStyle)
	ea.BlurredStyle = styleEditor(ea.BlurredStyle)

	vp := viewport.New(60, 15)
	pvp := viewport.New(60, 15)

	cwd, _ := os.Getwd()

	banner := buildBanner(vp.Width)

	m := &model{
		textarea:    ta,
		editArea:    ea,
		viewport:    vp,
		perusalVp:   pvp,
		messages:    []string{},
		brain:       b,
		focus:       focusInput,
		currentPath: cwd,
		showTree:    true, // Show tree by default
		banner:      banner,

		// Thinking / Agentic Process State
		isThinking: false,

		updater: NewAsyncUpdateManager(),

		// Prompt History
		promptHistory: []string{},
		historyIndex:  -1, // -1 means not browsing history

		// Dynamic Commands from Extensions
		dynamicCommands: make(map[string]brain.CLICommand),

		// Non-blocking Engine
		reactor: reactor.New(),
		md:      reactor.NewMarkdownRenderer(vp.Width, b.Config().(*sys.Config).UI.Theme),

		// Anyisland Management
		isManaged: sys.IsManagedByAnyisland(),

		// Sidebar
		sidebar: NewSidebarManager(),
	}

	m.loadDynamicCommands()
	// Load initial tree
	m.loadTree(cwd)

	// Attempt to restore state
	// Priority 1: Hot-Swap State (explicit file path)
	if resumeStateFile != "" {
		content, err := os.ReadFile(resumeStateFile)
		if err == nil {
			var state chatState
			if json.Unmarshal(content, &state) == nil {
				m.messages = state.Messages
				m.textarea.SetValue(state.Input)
				// Clean up the temp file
				os.Remove(resumeStateFile)

				// Append a system note about the update
				ensureBanner(&m.messages, banner)

				updateMsg := tuiBadge("updated", TuiBg, TuiSuccess) + " " + subtleStyle.Render("resumed session")

				m.messages = append(m.messages, updateMsg)

				m.viewport.SetContent(m.renderMessages())
				m.viewport.GotoBottom()
				return m
			}
		}
	}

	// Priority 2: Persistent Session State (Brain Memory)
	var state chatState
	sessionID := b.GetSessionID()
	if err := b.RecallState(sessionID, &state); err == nil {
		b.SetSessionID(sessionID)
		m.messages = state.Messages
		m.promptHistory = state.PromptHistory
		m.showTree = state.ShowSidebar
		ensureBanner(&m.messages, banner)
		m.textarea.SetValue(state.Input)
		m.viewport.SetContent(m.renderMessages())
		if m.viewport.TotalLineCount() <= m.viewport.Height {
			m.viewport.GotoTop()
		} else {
			m.viewport.GotoBottom()
		}
	} else {
		var lastSessionID string
		if err := b.RecallState("app:last_active_session", &lastSessionID); err == nil && lastSessionID != "" && lastSessionID != sessionID {
			if err := b.RecallState(lastSessionID, &state); err == nil {
				b.SetSessionID(lastSessionID)
				m.messages = state.Messages
				m.promptHistory = state.PromptHistory
				m.showTree = state.ShowSidebar
				ensureBanner(&m.messages, banner)
				m.textarea.SetValue(state.Input)
				m.viewport.SetContent(m.renderMessages())
				if m.viewport.TotalLineCount() <= m.viewport.Height {
					m.viewport.GotoTop()
				} else {
					m.viewport.GotoBottom()
				}
			} else {
				m.messages = append(m.messages, banner)
			}
		} else {
			m.messages = append(m.messages, banner)
		}
	}

	// Seamless Welcome for configured AI providers
	if len(m.messages) == 0 || !isBannerMessage(m.messages[0]) {
		m.messages = append(m.messages, banner)
	}
	if len(state.Messages) == 0 {
		cfg := b.Config().(*sys.Config)
		provider := cfg.Model.Provider
		modelName := shortenModelName(cfg.Model.Name)
		accent := TuiAccentDeep
		switch provider {
		case "openrouter":
			accent = TuiViolet
		case "byok":
			accent = TuiSuccess
		case "ollama":
			accent = TuiAssistant
		}
		if provider == "" {
			provider = "auto"
		}
		badge := tuiBadge(strings.ToUpper(provider), TuiBg, accent)
		modelLabel := modelName
		if modelLabel == "" {
			modelLabel = "no model selected"
		}
		m.messages = append(m.messages, badge+" "+titleStyle.Render(modelLabel))
		detail := "type a request or /help to inspect commands"
		if provider == "ollama" {
			detail = "local runtime ready · type a request or /help"
		} else if provider == "openrouter" {
			detail = "remote runtime ready · type a request or /help"
		} else if provider == "byok" {
			detail = "custom endpoint ready · type a request or /help"
		}
		m.messages = append(m.messages, subtleStyle.Render(detail))
		m.messages = append(m.messages, subtleStyle.Render("workspace ")+aiStyle.Render(m.brain.GetSessionPath()))
		m.renderMessages()
		m.updateViewport()
		m.viewport.GotoTop()
	}

	return m
}

func (m *model) Init() tea.Cmd {
	cmds := []tea.Cmd{
		textarea.Blink,
		waitForStatus(),
	}

	if !m.isManaged {
		cmds = append(cmds,
			m.updater.CheckUpdateCmd(false), // Initial check
			waitForUpdateTick(),             // Schedule next check
		)
	}

	return tea.Batch(cmds...)
}

func (m *model) Update(msg tea.Msg) (tea.Model, tea.Cmd) {
	var (
		tiCmd tea.Cmd
		vpCmd tea.Cmd
		eaCmd tea.Cmd
		pvCmd tea.Cmd
	)

	// Mark state as dirty for any message that isn't a recording tick
	if _, ok := msg.(recordTickMsg); !ok {
		m.isDirty = true
	}

	// Update components based on focus and message type
	switch msg := msg.(type) {
	case tea.KeyMsg:
		switch m.focus {
		case focusInput:
			m.textarea, tiCmd = m.textarea.Update(msg)

			// Adaptive Height: Adjust textarea height based on content
			lines := strings.Count(m.textarea.Value(), "\n") + 1
			newHeight := lines
			if newHeight < 3 {
				newHeight = 3
			}
			if newHeight > 10 {
				newHeight = 10
			}
			if newHeight != m.textarea.Height() {
				m.textarea.SetHeight(newHeight)
				m.applyLayout()
			}
		case focusConvo:
			m.viewport, vpCmd = m.viewport.Update(msg)
		case focusTree:
			m.perusalVp, pvCmd = m.perusalVp.Update(msg)
		case focusEdit:
			m.editArea, eaCmd = m.editArea.Update(msg)
		}
	default:
		// Always update for non-key messages (Resize, Blink, etc.)
		m.textarea, tiCmd = m.textarea.Update(msg)
		m.editArea, eaCmd = m.editArea.Update(msg)
		m.viewport, vpCmd = m.viewport.Update(msg)
		m.perusalVp, pvCmd = m.perusalVp.Update(msg)
	}

	switch msg := msg.(type) {
	case tea.WindowSizeMsg:
		wasAtTop := m.viewport.AtTop()
		wasAtBottom := m.viewport.AtBottom()
		prevYOffset := m.viewport.YOffset

		m.width = msg.Width
		m.height = msg.Height
		m.applyLayout()

		// Defer expensive rendering to a command to avoid hanging the UI
		return m, func() tea.Msg {
			content := m.renderMessages()
			return layoutMsg{
				content:     content,
				wasAtBottom: wasAtBottom,
				wasAtTop:    wasAtTop,
				prevOffset:  prevYOffset,
			}
		}

	case layoutMsg:
		m.historyRendered = msg.content
		m.updateViewport()
		if msg.wasAtBottom {
			m.viewport.GotoBottom()
		} else if msg.wasAtTop {
			m.viewport.GotoTop()
		} else {
			m.viewport.SetYOffset(msg.prevOffset)
			if m.viewport.PastBottom() {
				m.viewport.GotoBottom()
			}
		}
		return m, nil

	case tea.KeyMsg:
		// Universal focus switcher: Tab cycles Input → Convo → Tree → Input
		if msg.String() == "tab" && m.focus != focusEdit {
			switch m.focus {
			case focusInput:
				m.focus = focusConvo
				m.textarea.Blur()
			case focusConvo:
				m.focus = focusTree
			case focusTree:
				m.focus = focusInput
				m.textarea.Focus()
			}
			return m, nil
		}

		if msg.String() == "esc" {
			if m.focus == focusEdit {
				m.focus = focusTree
				m.editArea.Blur()
				if m.currentPath != "" {
					m.openFile(m.currentPath)
				}
				return m, nil
			}
			if m.focus == focusTree && m.isFileOpen {
				m.closeFile()
				return m, nil
			}
			m.focus = focusInput
			m.textarea.Focus()
			m.suggestions = nil
			return m, nil
		}

		// Handle active focus
		var cmd tea.Cmd
		switch m.focus {
		case focusInput:
			// Intervention handling takes priority
			if m.pendingIntervention != nil {
				return m.handleInterventionKey(msg)
			}
			return m.handleChatKey(msg)
		case focusConvo:
			return m.handleConvoKey(msg)
		case focusTree:
			return m.handlePerusalKey(msg)
		case focusEdit:
			return m.handleEditKey(msg)
		}
		return m, cmd

	case recordTickMsg:
		if m.isRecording {
			// Efficiency: If nothing has changed since the last tick, just increment the counter
			// of the last frame instead of re-rendering the entire view.
			if !m.isDirty && len(m.recordedFrames) > 0 {
				m.recordedFrames[len(m.recordedFrames)-1].ticks++
				return m, recordTick()
			}

			m.isCapturing = true
			currentView := m.View()
			m.isCapturing = false
			m.isDirty = false // Reset dirty flag after capture

			if len(m.recordedFrames) > 0 && m.recordedFrames[len(m.recordedFrames)-1].content == currentView {
				m.recordedFrames[len(m.recordedFrames)-1].ticks++
			} else {
				m.recordedFrames = append(m.recordedFrames, recordedFrame{
					content: currentView,
					ticks:   1,
				})
			}
			return m, recordTick()
		}
		return m, nil

	case recordingProgressMsg:
		m.encodingCurrent = msg.Current
		m.encodingTotal = msg.Total
		return m, nil

	case recordingFinishedMsg:
		m.isEncoding = false
		m.messages = append(m.messages, systemStyle.Render(" RECORDING COMPLETE ")+"\n"+helpStyle.Render("🎬 Saved to: "+msg.Path))
		return m, m.asyncRender()

	case recordingErrorMsg:
		m.isEncoding = false
		m.recordingErr = msg.Err
		m.messages = append(m.messages, errorStyle.Render(" RECORDING FAILED ")+"\n"+helpStyle.Render(msg.Err.Error()))
		return m, m.asyncRender()

	case brain.Response:
		m.isThinking = false
		if msg.Error != nil {
			// Check if this is an intervention request
			var interventionErr *tooling.InterventionError
			if errors.As(msg.Error, &interventionErr) {
				m.pendingIntervention = &interventionState{
					title:    interventionErr.Title,
					choices:  interventionErr.Choices,
					selected: 0,
					resume: func(choice string) (interface{}, error) {
						return interventionErr.Resume(choice)
					},
					requestID: uuid.NewString(),
				}
				m.messages = append(m.messages, m.renderInterventionSelector())
				m.viewport.SetContent(m.renderMessages())
				m.viewport.GotoBottom()
				return m, nil // Wait for user input
			}
			m.messages = append(m.messages, errorStyle.Render(" BRAIN ERROR ")+"\n"+msg.Error.Error())
		} else if m.wasStreaming {
			// Response already handled by streaming, just reset flag
			m.wasStreaming = false

			// Proactive Recommendations UI (for streaming case)
			if meta, ok := msg.Metadata["recommendations"].([]prompt.Recommendation); ok && len(meta) > 0 {
				m.messages = append(m.messages, m.renderRecommendations(meta))
			}
		} else {
			// Label: Auracle
			m.messages = append(m.messages, aiStyle.Render("Auracle: ")+m.styleMessage(msg.Content))

			// Proactive Recommendations UI
			if meta, ok := msg.Metadata["recommendations"].([]prompt.Recommendation); ok && len(meta) > 0 {
				m.messages = append(m.messages, m.renderRecommendations(meta))
			}
		}

		// Archive the final active block into permanent history
		if m.activeBlock != "" {
			m.messages = append(m.messages, "BLOCK:"+m.activeBlock)
			m.activeBlock = ""
		}

		m.agentState.Active = false
		if m.agentState.Phase == "" {
			m.agentState.Phase = "done"
		}
		m.saveState()
		m.focus = focusInput
		m.textarea.Focus()

		if m.isAuracleMode {
			m.isAuracleMode = false
			turns := ""
			if n, ok := msg.Metadata["agent_turns"]; ok {
				turns = fmt.Sprintf(" (%v turns)", n)
			}
			m.messages = append(m.messages, auracleStyle.Render(" AURACLE MODE ")+subtleStyle.Render(" COMPLETED"+turns))
			return m, m.asyncRender()
		}

		return m, m.asyncRender()

	case checkUpdateTickMsg:
		return m, tea.Batch(
			m.updater.CheckUpdateCmd(false),
			waitForUpdateTick(),
		)

	case agentStateMsg:
		m.agentState = brain.AgentState(msg)
		if m.agentState.Active {
			m.isThinking = true
		}
		return m, nil

	case statusMsg:
		ev := StatusEvent(msg)
		m.lastStatus = ev
		m.machineLog = append(m.machineLog, ev)
		if len(m.machineLog) > 40 {
			m.machineLog = m.machineLog[len(m.machineLog)-40:]
		}
		// Immediate O(1) viewport update
		m.activeBlock = m.renderActivityBlock(ev)
		m.updateViewport()
		return m, waitForStatus()

	case usageMsg:
		m.lastUsage = vmodel.Usage(msg)
		return m, nil

	case fsEventMsg:
		// Reload current tree if directory changed or if we are in focus
		m.loadTree(m.currentPath)
		return m, m.asyncRender()

	case streamDeltaMsg:
		if !m.isStreaming {
			m.isStreaming = true
			m.wasStreaming = true
		}
		m.streamingContent.WriteString(msg.Delta)
		m.lastStreamContent = m.renderStreamBlock(m.streamingContent.String())
		// Immediate O(1) viewport update (bypassing full re-render)
		m.updateViewport()
		return m, nil

	case streamDoneMsg:
		m.isStreaming = false
		full := aiStyle.Render("Auracle: ") + m.styleMessage(msg.FullContent)
		m.messages = append(m.messages, full)
		m.wasStreaming = true
		m.streamingContent.Reset()
		m.lastStreamContent = ""
		m.focus = focusInput
		m.textarea.Focus()
		return m, m.asyncRender()

	case []brain.ModelDiscovery:
		m.allModelDiscoveries = msg
		// If we are currently typing /models /use, refresh suggestions
		val := m.textarea.Value()
		if strings.Contains(val, "/models /use") {
			m.updateSuggestions(val)
		}

	case UpdateAvailableMsg:
		m.updateVersion = msg.Latest.TagName
		m.messages = append(m.messages, systemStyle.Render(" UPDATE FOUND ")+"\n"+helpStyle.Render(fmt.Sprintf("Version %s is available. Downloading and installing now...", m.updateVersion)))
		return m, tea.Batch(m.asyncRender(), m.updater.DownloadUpdateCmd(msg.Latest))

	case UpdateReadyMsg:
		m.updateReady = true
		m.messages = append(m.messages, systemStyle.Render(" UPDATE READY ")+"\n"+helpStyle.Render("A new version has been downloaded. Please restart vibeaura to apply."))
		return m, m.asyncRender()

	case UpdateNoUpdateMsg:
		m.messages = append(m.messages, subtleStyle.Render("✅  Vibeauracle is already up to date."))
		return m, m.asyncRender()

	case interventionResultMsg:
		m.isThinking = false
		if msg.err != nil {
			m.messages = append(m.messages, errorStyle.Render(" ACTION ERROR ")+"\n"+msg.err.Error())
		} else if result, ok := msg.result.(*tooling.ToolResult); ok {
			if result.Error != nil {
				m.messages = append(m.messages, errorStyle.Render(" TOOL ERROR ")+"\n"+result.Error.Error())
			} else {
				m.messages = append(m.messages, aiStyle.Render("Tool: ")+m.styleMessage(result.Content))
			}
		} else if msg.result != nil {
			m.messages = append(m.messages, aiStyle.Render("Result: ")+fmt.Sprintf("%v", msg.result))
		} else {
			m.messages = append(m.messages, subtleStyle.Render("✓ Action completed"))
		}
		m.saveState()
		return m, m.asyncRender()
	}

	return m, tea.Batch(tiCmd, vpCmd, eaCmd, pvCmd)
}

func (m *model) renderRecommendations(recs []prompt.Recommendation) string {
	var rb strings.Builder
	rb.WriteString(lipgloss.NewStyle().Foreground(TuiAccent).Bold(true).Render("▸ recommendations"))
	for _, r := range recs {
		rb.WriteString("\n" + aiStyle.Render("• "+r.Title) + " " + helpStyle.Render(r.Description))
	}
	return rb.String()
}
