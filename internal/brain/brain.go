package brain

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nathfavour/vibeauracle/auth"
	"github.com/nathfavour/vibeauracle/connect"
	vcontext "github.com/nathfavour/vibeauracle/context"
	"github.com/nathfavour/vibeauracle/internal/doctor"
	"github.com/nathfavour/vibeauracle/internal/vibe"
	"github.com/nathfavour/vibeauracle/internal/watcher"
	"github.com/nathfavour/vibeauracle/mcp"
	"github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/nathfavour/vibeauracle/tooling"
	"github.com/nathfavour/vibeauracle/vault"
)

func New() *Brain {
	cm, err := sys.NewConfigManager()
	if err != nil {
		// Fatal error if we can't load config
		panic(fmt.Sprintf("failed to initialize config manager: %v", err))
	}
	cfg, _ := cm.Load()
	v, _ := vault.New("vibeauracle", cfg.DataDir)
	guard := tooling.NewSecurityGuard()

	b := &Brain{
		monitor:  sys.NewMonitor(),
		config:   cfg,
		cm:       cm,
		auth:     auth.NewHandler(),
		vault:    v,
		security: guard,
		sessions: make(map[string]*tooling.Session),
		detector: NewLoopDetector(10),
		extMgr:   vibe.NewManager(cfg.DataDir),
	}

	_ = b.extMgr.LoadAll()
	_ = b.extMgr.InitializeDefaults()

	b.fs = sys.NewLocalFS("")
	b.skillDirectories = b.DiscoverSkills()
	b.tools = tooling.Setup(b.fs, b.monitor, b.security)
	vibe.RegisterExtensions(context.Background(), b.extMgr, b.tools)

	// External MCP servers are registered lazily: the registry keeps working
	// offline while MCP tools attach in the background.
	if mgr, err := mcp.LoadManager(); err == nil && len(mgr.ServerNames()) > 0 {
		b.mcpMgr = mgr
		b.tools.RegisterProvider(mgr.ToolProvider())
		go func() {
			syncCtx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
			defer cancel()
			_ = b.tools.Sync(syncCtx)
		}()
	}

	if b.normalizeConfig() {
		_ = cm.Save(cfg)
	}

	b.initProvider()
	var provider model.Provider
	if b.model != nil {
		provider = b.model.Provider()
	}
	b.memory = vcontext.NewMemory(provider)
	b.prompts = prompt.New(cfg, b.memory, &prompt.NoopRecommender{}, b.model)
	if cwd, err := os.Getwd(); err == nil {
		b.prompts.SetProjectContext(projectBrief(cwd))
	}
	b.syncRuntimeWiring()

	go b.autodetectBestModel()

	doctor.RegisterHealer(func(issue string) {
		go b.Heal(context.Background(), issue)
	})

	return b
}

func (b *Brain) Shutdown() error {
	b.connMu.Lock()
	conn := b.connector
	b.connector = nil
	b.connMu.Unlock()
	if conn != nil {
		_ = conn.Close()
	}
	if b.watcher != nil {
		b.watcher.Stop()
	}
	if b.mcpMgr != nil {
		_ = b.mcpMgr.Close()
	}
	return nil
}

// MCP returns the Brain's MCP manager (may be nil).
func (b *Brain) MCP() *mcp.Manager { return b.mcpMgr }

// RefreshMCP reloads MCP configuration and tool registration after a CRUD
// operation so new servers are usable without restarting the process.
func (b *Brain) RefreshMCP(ctx context.Context) error {
	if b.mcpMgr != nil {
		if err := b.mcpMgr.Reload(); err != nil {
			return err
		}
	} else {
		mgr, err := mcp.LoadManager()
		if err != nil {
			return err
		}
		if len(mgr.ServerNames()) == 0 {
			return nil
		}
		b.mcpMgr = mgr
		b.tools.RegisterProvider(mgr.ToolProvider())
	}
	return b.tools.Sync(ctx)
}

// Tools exposes the tool registry.
func (b *Brain) Tools() *tooling.Registry { return b.tools }

func (b *Brain) ensureConnector() *connect.Connector {
	b.connMu.Lock()
	defer b.connMu.Unlock()
	if b.connector == nil {
		conn, _ := connect.NewConnector(context.Background())
		b.connector = conn
	}
	return b.connector
}

func (b *Brain) StartConnector() string {
	c := b.ensureConnector()
	if c == nil {
		return ""
	}
	return c.GetAddress()
}

func (b *Brain) GetConnectorAddress() string { return b.StartConnector() }

// StartWatcher lazily starts filesystem watching for interactive sessions.
func (b *Brain) StartWatcher() {
	b.watcherOnce.Do(func() {
		w, err := watcher.New()
		if err != nil || w == nil {
			return
		}
		if cwd, err := os.Getwd(); err == nil {
			_ = w.AddRoot(cwd)
		}
		w.SubscribeFunc(func(e watcher.Event) {
			if b.OnFilesystemEvent != nil {
				b.OnFilesystemEvent(e)
			}
		})
		b.watcher = w
		w.Start()
	})
}

func (b *Brain) GetVault() *vault.Vault {
	return b.vault
}

func (b *Brain) ShareSession(sessionType, permissions, targetUser string, allowedClients []string) (string, error) {
	c := b.ensureConnector()
	if c == nil {
		return "", fmt.Errorf("connector not initialized")
	}
	sess := c.CreateSharedSession(sessionType, permissions, targetUser, allowedClients)
	return sess.ID, nil
}

func (b *Brain) Process(ctx context.Context, reqObj interface{}) (interface{}, error) {
	var req Request

	switch r := reqObj.(type) {
	case Request:
		req = r
	case *Request:
		req = *r
	case map[string]interface{}:
		req.ID, _ = r["id"].(string)
		req.Content, _ = r["content"].(string)
		if intent, ok := r["intent"].(string); ok {
			req.Intent = Intent(intent)
		}
		req.Provider, _ = r["provider"].(string)
		req.Model, _ = r["model"].(string)
	default:
		return Response{}, fmt.Errorf("unsupported request type: %T", reqObj)
	}

	if req.Intent == "completion" {
		activeModel := b.model
		if req.Provider != "" {
			provider, configMap, err := b.providerConfigFor(req.Provider, req.Model)
			if err != nil {
				return Response{}, err
			}
			p, err := model.GetProvider(provider, configMap)
			if err != nil {
				return Response{}, fmt.Errorf("initializing custom provider %s: %w", req.Provider, err)
			}
			activeModel = model.New(p)
		}

		if activeModel == nil || activeModel.Provider() == nil {
			return Response{}, fmt.Errorf("no model available for completion")
		}

		gen, err := activeModel.Provider().Generate(ctx, req.Content)
		if err != nil {
			return Response{}, err
		}

		return Response{
			Content:   gen.Content,
			Reasoning: gen.Reasoning,
		}, nil
	}

	// External vibes/agents don't want to see our internal TUI/doctor status updates.
	silent := req.Intent == prompt.IntentVibe

	if !silent {
		tooling.ReportStatus("🧠", "think", "Processing request...")
	}

	// Handle per-request provider/model override
	activeModel := b.model
	if req.Provider != "" {
		if !silent {
			tooling.ReportStatus("🔌", "adapter", fmt.Sprintf("Using adapter: %s", req.Provider))
		}
		provider, configMap, err := b.providerConfigFor(req.Provider, req.Model)
		if err != nil {
			return Response{}, err
		}
		p, err := model.GetProvider(provider, configMap)
		if err != nil {
			return Response{}, fmt.Errorf("initializing custom provider %s: %w", req.Provider, err)
		}
		activeModel = model.New(p)
	}

	if activeModel == nil || activeModel.Provider() == nil {
		if !silent {
			tooling.ReportStatus("❌", "error", "No AI model configured")
		}
		return Response{}, fmt.Errorf("no AI model configured. Run 'vibeaura auth' to set up a provider")
	}

	sessionID := b.GetSessionID()
	session, ok := b.sessions[sessionID]
	if !ok {
		var storedSession tooling.Session
		if err := b.RecallState(sessionID+"_obj", &storedSession); err == nil {
			session = &storedSession
		} else {
			session = tooling.NewSession(sessionID)
		}
		b.sessions[sessionID] = session
	}

	snapshot, _ := b.monitor.GetSnapshot()
	if !silent {
		tooling.ReportStatus("👁️", "perceive", fmt.Sprintf("CWD: %s", snapshot.WorkingDir))
	}

	var activeAgent *sys.CustomAgent
	if b.config.Agent.Mode == "custom" {
		for i := range b.config.Agent.CustomAgents {
			if b.config.Agent.CustomAgents[i].Name == b.config.Agent.ActiveCustom {
				activeAgent = &b.config.Agent.CustomAgents[i]
				break
			}
		}
	}

	var customTools []string
	if activeAgent != nil && len(activeAgent.Tools) > 0 {
		customTools = activeAgent.Tools
	}
	toolDefs := b.agentToolDefinitions(customTools)
	if !silent {
		tooling.ReportStatus("🔧", "tools", fmt.Sprintf("Loaded %d tools", len(b.tools.List())))
	}

	b.memory.AddToWindow(req.ID, req.Content, "user_prompt")
	if !silent {
		tooling.ReportStatus("🧠", "memory", "Analyzing conversation context...")
	}

	recentHistory := ""
	if len(session.Threads) > 0 {
		var hb strings.Builder
		hb.WriteString("\nRECENT CONVERSATION HISTORY:\n")
		start := 0
		if len(session.Threads) > 5 {
			start = len(session.Threads) - 5
		}
		for _, t := range session.Threads[start:] {
			hb.WriteString(fmt.Sprintf("User: %s\nAssistant: %s\n", t.Prompt, t.Response))
		}
		recentHistory = hb.String()
	}

	augmentedPrompt := ""
	var recs []prompt.Recommendation
	var promptIntent prompt.Intent

	if b.config.Prompt.Enabled && b.prompts != nil {
		if !silent {
			tooling.ReportStatus("📝", "prompt", "Selecting prompt strategy...")
		}

		env, builtRecs, err := b.prompts.Build(ctx, req.Content, snapshot, toolDefs, recentHistory)
		if err != nil {
			if !silent {
				tooling.ReportStatus("❌", "error", fmt.Sprintf("Prompt build failed: %v", err))
			}
			return Response{}, fmt.Errorf("building prompt: %w", err)
		}
		if ignored, ok := env.Metadata["ignored"].(bool); ok && ignored {
			if !silent {
				tooling.ReportStatus("⏭️", "skip", "Empty/invalid prompt ignored")
			}
			return Response{Content: "(ignored empty/invalid prompt)"}, nil
		}
		augmentedPrompt = env.Prompt
		recs = builtRecs
		promptIntent = env.Intent

		if req.Intent != "" {
			promptIntent = req.Intent
		}

		if !silent {
			tooling.ReportStatus("✅", "prompt", fmt.Sprintf("Strategy: %s", promptIntent))
		}
	} else {
		if !silent {
			tooling.ReportStatus("📝", "prompt", "Using fallback prompt builder")
		}
		snippets, _ := b.memory.Recall(ctx, req.Content, snapshot.WorkingDir)
		contextStr := strings.Join(snippets, "\n")
		augmentedPrompt = fmt.Sprintf(`System Context:
%s

RECENT CONVERSATION HISTORY:
%s

System CWD: %s
Available Tools (name(params): description; * = required):
%s

%s

User Request (Thread ID: %s):
%s`, contextStr, recentHistory, snapshot.WorkingDir, toolDefs, prompt.ToolProtocolInstructions, req.ID, req.Content)
	}

	if b.config.Agent.Mode == "auracle" || b.config.Agent.Mode == "vibe" {
		if !silent {
			tooling.ReportStatus("🔮", "agent-auracle", "Executing via internal Auracle...")
		}
	}

	if activeAgent != nil {
		if !silent {
			tooling.ReportStatus("🌌", "vibe-agent", fmt.Sprintf("Executing via Agentic Vibe: %s", activeAgent.Name))
		}
		augmentedPrompt = fmt.Sprintf("Agentic Vibe Instructions: %s\n\n%s", activeAgent.Prompt, augmentedPrompt)
	}

	return b.runAgent(ctx, agentRunParams{
		activeModel: activeModel,
		session:     session,
		sessionID:   sessionID,
		req:         req,
		basePrompt:  augmentedPrompt,
		intent:      promptIntent,
		silent:      silent,
		recs:        recs,
	})
}
