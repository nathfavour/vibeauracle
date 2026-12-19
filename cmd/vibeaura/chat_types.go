package main

import (
	"os"
	"strings"
	"time"

	"github.com/charmbracelet/bubbles/textarea"
	"github.com/charmbracelet/bubbles/viewport"
	"github.com/charmbracelet/lipgloss"
	"github.com/nathfavour/vibeauracle/brain"
	"github.com/nathfavour/vibeauracle/internal/watcher"
	vmodel "github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/reactor"
)

type focus int

const (
	focusInput focus = iota // Input text area
	focusConvo              // Conversation viewport (scrollable)
	focusTree               // Tree/file pane (scrollable)
	focusEdit               // File editor (when editing a file)
)

type recordedFrame struct {
	content string
	ticks   int
}

type usageMsg vmodel.Usage

type agentStateMsg brain.AgentState

type fsEventMsg watcher.Event

type model struct {
	viewport viewport.Model

	perusalVp viewport.Model

	messages []string

	textarea textarea.Model

	editArea textarea.Model

	brain *brain.Brain

	width int

	height int

	initialized bool

	showTree bool

	focus focus

	treeEntries []os.DirEntry

	treeCursor int

	currentPath string

	isFileOpen bool

	banner string

	suggestions []string

	suggestionIdx int

	triggerChar string // '/' or '#'

	isCapturing bool

	// Usage monitoring

	lastUsage vmodel.Usage

	// Recording state

	isRecording    bool
	recordingID    string
	recordedFrames []recordedFrame
	recordTicker   *time.Ticker
	isDirty        bool

	// Recording progress feedback
	isEncoding      bool
	encodingCurrent int
	encodingTotal   int
	recordingErr    error
	// Model selection & filtering
	allModelDiscoveries []brain.ModelDiscovery
	suggestionFilter    string
	isFilteringModels   bool

	// Thinking / Agentic Process State
	machineLog []StatusEvent
	agentState brain.AgentState
	isThinking bool
	lastStatus StatusEvent

	// Updater
	updater       *AsyncUpdateManager
	updateReady   bool
	updateVersion string

	// Action Confirmation / Intervention
	pendingIntervention *interventionState

	// Prompt History (arrow up/down to cycle)
	promptHistory []string
	historyIndex  int
	tempPrompt    string // Stores current input when browsing history

	// Streaming response
	streamingContent strings.Builder
	isStreaming      bool
	wasStreaming     bool

	// Dynamic Commands from Extensions
	dynamicCommands map[string]brain.CLICommand

	// Anyisland Management
	isManaged bool

	// Auracle Mode
	isAuracleMode bool

	// Sidebar
	sidebar *SidebarManager

	// Non-blocking Engine
	reactor *reactor.Reactor
	md      *reactor.MarkdownRenderer

	// Memoization
	lastViewportWidth int
	lastMessageCount  int
	lastStreamContent string

	// Buffering for O(1) updates
	historyRendered string // Fully rendered stable history
	activeBlock     string // Currently active thinking/streaming content
}

type layoutMsg struct {
	content     string
	wasAtBottom bool
	wasAtTop    bool
	prevOffset  int
}
type recordTickMsg time.Time

type recordingProgressMsg struct {
	Current int
	Total   int
}

type recordingFinishedMsg struct {
	Path string
}

type recordingErrorMsg struct {
	Err error
}

type checkUpdateTickMsg time.Time

// interventionState holds data for a pending user confirmation.
type interventionState struct {
	title     string
	choices   []string
	selected  int
	resume    func(choice string) (interface{}, error)
	requestID string // To track the original request
}

type StatusEvent struct {
	Message string
	Step    string // "plan", "exec", "reflect"
	Type    string // "think", "decision", "action", "delegation", "modification"
	Extra   string // Optional detailed data (command, diff, etc)
}

// Global channel for streaming thinking steps
var StatusStream = make(chan StatusEvent, 100)

type statusMsg StatusEvent

// streamDeltaMsg represents a streaming response chunk
type streamDeltaMsg struct {
	Delta string
}

// streamDoneMsg signals streaming has completed
type streamDoneMsg struct {
	FullContent string
}

// interventionResultMsg is sent after the user makes a choice in an intervention.
type interventionResultMsg struct {
	result interface{}
	err    error
}

type chatState struct {
	Messages      []string `json:"messages"`
	Input         string   `json:"input"`
	PromptHistory []string `json:"prompt_history"`
	ShowSidebar   bool     `json:"show_sidebar"`
	SessionID     string   `json:"session_id"`
	WorkingDir    string   `json:"working_dir"`
	Provider      string   `json:"provider"`
	Model         string   `json:"model"`
	AgentMode     string   `json:"agent_mode"`
}

var (
	titleStyle = lipgloss.NewStyle().Bold(true).Foreground(TuiText)

	userStyle = lipgloss.NewStyle().Foreground(TuiUser).Bold(true)

	aiStyle = lipgloss.NewStyle().Foreground(TuiAssistant).Bold(true)

	systemStyle = lipgloss.NewStyle().
			Foreground(TuiAccent).
			Background(TuiSurfaceAlt).
			Padding(0, 1).
			Bold(true)

	subtleStyle = lipgloss.NewStyle().Foreground(TuiMuted)

	errorStyle = lipgloss.NewStyle().Foreground(TuiError).Bold(true)

	helpStyle = lipgloss.NewStyle().Foreground(TuiMuted)

	tagStyle = lipgloss.NewStyle().Foreground(TuiWarning).Bold(true)

	suggestionStyle = lipgloss.NewStyle().
			Foreground(TuiText).
			Background(TuiSurface)

	// Intervention/Approval selector styles
	interventionBoxStyle = lipgloss.NewStyle().
				Border(lipgloss.RoundedBorder()).
				BorderForeground(TuiWarning).
				Padding(1, 2).
				MarginTop(1)

	interventionTitleStyle = lipgloss.NewStyle().Foreground(TuiWarning).Bold(true)

	interventionChoiceStyle = lipgloss.NewStyle().Foreground(TuiMuted).PaddingLeft(2)

	interventionSelectedStyle = lipgloss.NewStyle().
					Foreground(TuiText).
					Background(lipgloss.Color("#92400E")).
					Bold(true).
					PaddingLeft(2)

	auracleStyle = lipgloss.NewStyle().
			Foreground(TuiBg).
			Background(TuiAccentDeep).
			Padding(0, 1).
			Bold(true)
)

var allCommands = []string{
	"/help", "/status", "/cwd", "/version", "/clear", "/exit", "/show-tree", "/sidebar", "/copy", "/shot", "/record", "/auth", "/mcp", "/lang", "/sys", "/skill", "/models", "/agent", "/session", "/export", "/resume", "/update", "/restart", "/heal", "/connect", "/share", "/auracle",
}

var subCommands = map[string][]string{
	"/auth":    {"/ollama", "/openrouter", "/byok"},
	"/mcp":     {"/list", "/tools", "/add", "/remove", "/logs", "/call"},
	"/lang":    {"/detect", "/outline", "/index", "/check"},
	"/sys":     {"/stats", "/env", "/update", "/logs"},
	"/skill":   {"/list", "/info", "/load", "/disable"},
	"/models":  {"/list", "/use", "/pull"},
	"/agent":   {"/auracle", "/vibe", "/custom"},
	"/session": {"/list", "/clear"},
	"/connect": {"/list", "/new", "/join", "/close", "/clients"},
	"/share":   {"/browser", "/tui", "/stop"},
}
