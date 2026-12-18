package brain

import (
	"context"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/cenkalti/backoff/v4"
	"github.com/nathfavour/vibeauracle/auth"
	"github.com/nathfavour/vibeauracle/connect"
	vcontext "github.com/nathfavour/vibeauracle/context"
	"github.com/nathfavour/vibeauracle/copilot"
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

	// Detect the best available provider before constructing it once.
	if auth.IsGeminiCLIInstalled() {
		changed := false
		if !cfg.Model.UserConfigured && cfg.Model.Provider != "gemini-cli" {
			cfg.Model.Provider = "gemini-cli"
			cfg.Model.Name = "" // Let provider resolve from CLI settings
			changed = true
		}
		if changed {
			_ = cm.Save(cfg)
		}
	} else if copilot.IsAvailable() {
		changed := false
		if !cfg.Model.UserConfigured && cfg.Model.Provider != "copilot-sdk" {
			cfg.Model.Provider = "copilot-sdk"
			cfg.Model.Name = "gpt-4o"
			changed = true
		}
		if !cfg.Agent.UserConfigured && cfg.Agent.Mode != "sdk" {
			cfg.Agent.Mode = "sdk"
			changed = true
		}
		if changed {
			_ = cm.Save(cfg)
		}
	} else if (cfg.Model.Provider == "ollama" || cfg.Model.Provider == "") && (cfg.Model.Name == "llama3" || cfg.Model.Name == "") && !cfg.Model.UserConfigured {
		if token, _ := auth.GetGithubCLIToken(); token != "" {
			cfg.Model.Provider = "github-copilot"
			cfg.Model.Name = "gpt-4o"
			_ = cm.Save(cfg)
		}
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
	if b.copilotProvider != nil {
		return b.copilotProvider.Stop()
	}
	return nil
}

// MCP returns the Brain's MCP manager (may be nil).
func (b *Brain) MCP() *mcp.Manager { return b.mcpMgr }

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
			configMap := map[string]string{
				"model": req.Model,
			}
			configMap["endpoint"] = b.config.Model.Endpoint
			configMap["base_url"] = b.config.Model.Endpoint

			if b.vault != nil {
				if token, err := b.vault.Get("github_models_pat"); err == nil {
					configMap["token"] = token
				}
				if key, err := b.vault.Get("openai_api_key"); err == nil && key != "" {
					configMap["api_key"] = key
					configMap["provider_type"] = "openai"
				}
			}

			if configMap["token"] == "" {
				if token, _ := auth.GetGithubCLIToken(); token != "" {
					configMap["token"] = token
				}
			}

			p, err := model.GetProvider(req.Provider, configMap)
			if err != nil {
				return Response{}, fmt.Errorf("initializing custom provider %s: %w", req.Provider, err)
			}
			activeModel = model.New(p)
		}

		if activeModel == nil {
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
		configMap := map[string]string{
			"model": req.Model,
		}
		// Hydrate with necessary common configs (endpoint, etc)
		configMap["endpoint"] = b.config.Model.Endpoint
		configMap["base_url"] = b.config.Model.Endpoint

		// Credentials from vault
		if b.vault != nil {
			if token, err := b.vault.Get("github_models_pat"); err == nil {
				configMap["token"] = token
			}
			if key, err := b.vault.Get("openai_api_key"); err == nil && key != "" {
				configMap["api_key"] = key
				configMap["provider_type"] = "openai"
			}
		}

		if configMap["token"] == "" {
			if token, _ := auth.GetGithubCLIToken(); token != "" {
				configMap["token"] = token
			}
		}

		p, err := model.GetProvider(req.Provider, configMap)
		if err != nil {
			return Response{}, fmt.Errorf("initializing custom provider %s: %w", req.Provider, err)
		}
		activeModel = model.New(p)
	}

	if activeModel == nil && !b.usingCopilotSDK {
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

	toolDefs := b.tools.GetPromptDefinitions(nil)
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
Available Tools (JSON-RPC 2.0 Style):
%s

User Request (Thread ID: %s):
%s`, contextStr, recentHistory, snapshot.WorkingDir, toolDefs, req.ID, req.Content)
	}

	if b.config.Agent.Mode == "sdk" && b.usingCopilotSDK && b.copilotProvider != nil {
		if !silent {
			tooling.ReportStatus("🚀", "agent-sdk", "Delegating task to native Copilot SDK runtime...")
		}
		resp, reasoning, usage, err := b.copilotProvider.Generate(ctx, augmentedPrompt, true)
		if err != nil {
			if !silent {
				tooling.ReportStatus("❌", "error", fmt.Sprintf("SDK Agent error: %v", err))
			}
			return Response{}, fmt.Errorf("sdk agent execution: %w", err)
		}
		if !silent {
			tooling.ReportStatus("✅", "done", "SDK Agent completed task")
		}
		_ = b.memory.Store(req.ID, resp)
		_ = b.StoreState(sessionID+"_obj", session)
		return Response{
			Content:   resp,
			Reasoning: reasoning,
			Metadata: map[string]interface{}{
				"recommendations": recs,
				"usage":           usage,
			},
		}, nil
	}

	if b.config.Agent.Mode == "auracle" || b.config.Agent.Mode == "vibe" {
		if !silent {
			tooling.ReportStatus("🔮", "agent-auracle", "Executing via internal Auracle...")
		}
	}

	if b.config.Agent.Mode == "gemini" {
		if !silent {
			tooling.ReportStatus("✨", "agent-gemini", "Executing via native Gemini engine...")
		}
		// Ensure we are using the gemini-cli provider if in gemini agent mode
		if b.config.Model.Provider != "gemini-cli" {
			b.config.Model.Provider = "gemini-cli"
			b.initProvider()
		}
	}

	if b.config.Agent.Mode == "custom" {
		var activeAgent *sys.CustomAgent
		for _, a := range b.config.Agent.CustomAgents {
			if a.Name == b.config.Agent.ActiveCustom {
				activeAgent = &a
				break
			}
		}

		if activeAgent != nil {
			if !silent {
				tooling.ReportStatus("🌌", "vibe-agent", fmt.Sprintf("Executing via Agentic Vibe: %s", activeAgent.Name))
			}
			augmentedPrompt = fmt.Sprintf("Agentic Vibe Instructions: %s\n\n%s", activeAgent.Prompt, augmentedPrompt)

			if len(activeAgent.Tools) > 0 {
				toolDefs = b.tools.GetPromptDefinitions(activeAgent.Tools)
			}
		}
	}

	maxTurns := 10
	history := augmentedPrompt
	var fullResponse strings.Builder
	var fullReasoning strings.Builder
	var totalUsage model.Usage
	b.detector = NewLoopDetector(10)

	for i := 0; i < maxTurns; i++ {
		if !silent {
			tooling.ReportStatus("🔄", "loop", fmt.Sprintf("Turn %d/%d: Thinking...", i+1, maxTurns))
		}

		var resp string
		var reasoning string
		var usage model.Usage
		var generateErr error

		if b.usingCopilotSDK && b.copilotProvider != nil {
			generateErr = backoff.Retry(func() error {
				var err error
				var cUsage copilot.Usage
				resp, reasoning, cUsage, err = b.copilotProvider.Generate(ctx, history, true)
				usage = model.Usage{
					InputTokens:  cUsage.InputTokens,
					OutputTokens: cUsage.OutputTokens,
					TotalTokens:  cUsage.TotalTokens,
					Cost:         cUsage.Cost,
				}
				if err != nil {
					if ctx.Err() != nil {
						return backoff.Permanent(err)
					}
					if !silent {
						tooling.ReportStatus("⏳", "retry", fmt.Sprintf("Retrying (SDK)... (%v)", err))
					}
					return err
				}
				return nil
			}, backoff.WithContext(backoff.NewExponentialBackOff(), ctx))
		} else {
			generateErr = backoff.Retry(func() error {
				var err error
				var gen model.GeneratedResponse
				gen, err = activeModel.Provider().Generate(ctx, history)
				resp = gen.Content
				reasoning = gen.Reasoning
				usage = gen.Usage
				if err != nil {
					if ctx.Err() != nil {
						return backoff.Permanent(err)
					}
					if !silent {
						tooling.ReportStatus("⏳", "retry", fmt.Sprintf("Retrying thinking... (%v)", err))
					}
					return err
				}
				return nil
			}, backoff.WithContext(backoff.NewExponentialBackOff(), ctx))
		}

		if generateErr != nil {
			if !silent {
				tooling.ReportStatus("❌", "error", fmt.Sprintf("Model error: %v", generateErr))
			}
			doctor.Send("brain", "error", "Generation failed", map[string]any{"error": generateErr.Error(), "turn": i})
			return Response{}, fmt.Errorf("generating response: %w", generateErr)
		}

		totalUsage.InputTokens += usage.InputTokens
		totalUsage.OutputTokens += usage.OutputTokens
		totalUsage.TotalTokens += usage.TotalTokens
		totalUsage.Cost += usage.Cost

		// Handle reasoning (either from dedicated field or extracted from tags)
		turnReasoning := reasoning
		if turnReasoning == "" {
			turnReasoning = ExtractReasoning(resp)
		}
		if turnReasoning != "" {
			if fullReasoning.Len() > 0 {
				fullReasoning.WriteString("\n\n")
			}
			fullReasoning.WriteString(turnReasoning)
		}

		// Clean the response content for final output
		cleanResp := CleanResponse(resp)

		if b.detector.AddAction(resp) {
			if !silent {
				tooling.ReportStatus("🛑", "loop-detected", "Agent stuck in a repetitive loop. Halting.")
			}
			doctor.Send("brain", "warning", "Loop detected", map[string]any{"response": resp})
			finalContent := fullResponse.String()
			if cleanResp != "" {
				if finalContent != "" {
					finalContent += "\n\n"
				}
				finalContent += cleanResp
			}
			finalContent += "\n\n(Stopped: Loop detected)"
			return Response{
				Content:   finalContent,
				Reasoning: fullReasoning.String(),
			}, nil
		}

		if cleanResp != "" {
			if fullResponse.Len() > 0 {
				fullResponse.WriteString("\n\n")
			}
			fullResponse.WriteString(cleanResp)
		}

		preview := cleanResp
		if preview == "" {
			preview = "Executing tools..."
		}
		if len(preview) > 100 {
			preview = preview[:100] + "..."
		}
		if !silent {
			tooling.ReportStatus("💬", "response", preview)
		}

		executed, resultVal, interventionErr, execErr := b.executeToolCalls(ctx, resp, promptIntent)

		if interventionErr != nil {
			if !silent {
				tooling.ReportStatus("⚠️", "intervention", "User approval required")
			}
			return Response{}, interventionErr
		}

		if executed && b.detector.AddAction(resultVal) {
			if !silent {
				tooling.ReportStatus("🛑", "loop-detected", "Tool results are repetitive. Halting.")
			}
			finalContent := fullResponse.String() + "\n\n(Stopped: Loop detected in tool results)"
			return Response{
				Content:   finalContent,
				Reasoning: fullReasoning.String(),
			}, nil
		}

		if !executed {
			if !silent {
				tooling.ReportStatus("✅", "done", "Task complete")
			}
			finalContent := fullResponse.String()
			session.AddThread(&tooling.Thread{
				ID:       req.ID,
				Prompt:   req.Content,
				Response: finalContent,
				Metadata: map[string]interface{}{
					"prompt_intent":    promptIntent,
					"recommendations":  recs,
					"response_raw_len": len(finalContent),
					"usage":            totalUsage,
					"reasoning":        fullReasoning.String(),
				},
			})
			_ = b.memory.Store(req.ID, finalContent)
			_ = b.StoreState(sessionID+"_obj", session)
			return Response{
				Content:   finalContent,
				Reasoning: fullReasoning.String(),
				Metadata: map[string]interface{}{
					"recommendations": recs,
					"usage":           totalUsage,
				},
			}, nil
		}

		history += "\n" + resp

		if execErr != nil {
			if !silent {
				tooling.ReportStatus("❌", "tool", fmt.Sprintf("Tool error: %v", execErr))
			}
			history += fmt.Sprintf("\n\nObservation: Tool execution failed: %v\n\nContinue executing the remaining steps. Output the next tool call.", execErr)
		} else {
			resultPreview := resultVal
			if len(resultPreview) > 80 {
				resultPreview = resultPreview[:80] + "..."
			}
			if !silent {
				tooling.ReportStatus("✅", "tool", fmt.Sprintf("Result: %s", resultPreview))
			}
			history += fmt.Sprintf("\n\nObservation: Tool output:\n%s\n\nOriginal request: %s\n\nIf there are more steps to complete, output the next tool call now. Only provide a summary when ALL tasks are done.", resultVal, req.Content)
		}

		_ = b.memory.Store(req.ID+"_step_"+fmt.Sprint(i), resultVal)
	}

	if !silent {
		tooling.ReportStatus("⚠️", "limit", "Agent loop limit reached")
	}
	finalContent := fullResponse.String() + "\n\n(Stopped: Agent loop limit reached)"

	return Response{

		Content: finalContent,

		Reasoning: fullReasoning.String(),
	}, nil

}
