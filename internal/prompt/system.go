package prompt

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"time"
	"unicode/utf8"

	"github.com/nathfavour/vibeauracle/sys"
)

const (
	maxProjectInstructionsChars = 4000
	maxProjectRulesChars        = 3000
	maxRecallChars              = 1500
	maxHistoryChars             = 6000
	maxRepoMetaChars            = 800
	maxDeepKnowledgeChars       = 1500
	repoMetaTTL                 = 10 * time.Minute
	repoMetaTimeout             = 3 * time.Second
	perceiveCheckInterval       = 30 * time.Second
)

// System is the modular prompt engine: classify → layer instructions → build prompt → parse response.
type System struct {
	cfg         *sys.Config
	memory      Memory
	recommender Recommender
	model       Model

	// Budgeting to avoid unintended spend.
	recoUsed int
	// Offline project context (languages, markers) injected into prompts.
	projectContext string

	metaMu      sync.Mutex
	repoMetaKey string
	repoMeta    string
	repoMetaAt  time.Time
	perceiveMu  sync.Mutex
	perceiveAt  time.Time
}

func New(cfg *sys.Config, memory Memory, recommender Recommender, model Model) *System {
	return &System{cfg: cfg, memory: memory, recommender: recommender, model: model}
}

// SetProjectContext sets the offline project summary injected into prompts.
func (s *System) SetProjectContext(ctx string) { s.projectContext = ctx }

// SetRecommender updates the active recommender.
func (s *System) SetRecommender(r Recommender) {
	s.recommender = r
}

// SetModel updates the active background model.
func (s *System) SetModel(m Model) {
	s.model = m
}

// Build produces the prompt envelope for a user input.
func (s *System) Build(ctx context.Context, userText string, snapshot sys.Snapshot, toolDefs string, history string) (Envelope, []Recommendation, error) {
	intent := ClassifyIntent(userText)
	if s.cfg != nil && s.cfg.Prompt.Mode != "" {
		// Config can force a mode. "auto" keeps classification.
		mode := strings.ToLower(strings.TrimSpace(s.cfg.Prompt.Mode))
		switch mode {
		case "auto":
			// keep
		case "ask":
			intent = IntentAsk
		case "plan":
			intent = IntentPlan
		case "crud":
			intent = IntentCRUD
		}
	}

	if !LooksLikePrompt(userText) {
		return Envelope{Intent: intent, Prompt: "", Instructions: nil, Metadata: map[string]any{"ignored": true}}, nil, nil
	}

	instructions := s.layers(intent, snapshot.WorkingDir)

	// Learning layer: cheap recall injection.
	var recall string
	if s.cfg != nil && s.cfg.Prompt.LearningEnabled && s.memory != nil {
		snips, _ := s.memory.Recall(ctx, userText, snapshot.WorkingDir)
		if len(snips) > 0 {
			recall = clipRunes(strings.Join(snips, "\n"), maxRecallChars)
		}
	}

	prompt := s.compose(intent, instructions, recall, snapshot, toolDefs, userText, history)

	// Proactive Project Perception:
	// If we haven't indexed this project or the SHA changed, re-evaluate architectural info.
	if s.memory != nil && s.recommender != nil {
		go s.perceiveProject(ctx, snapshot.WorkingDir)
	}

	// Learning write-back: store a compact behavioral signal for future recall.
	if s.cfg != nil && s.cfg.Prompt.LearningEnabled && s.memory != nil {
		compact := userText
		if len(compact) > 160 {
			compact = compact[:160]
		}
		_ = s.memory.Store(fmt.Sprintf("prompt:%d", time.Now().UnixNano()), fmt.Sprintf("intent=%s text=%s", intent, compact))
	}

	recs, err := s.maybeRecommend(ctx, intent, userText, snapshot.WorkingDir)
	if err != nil {
		// Recommendations are best-effort and must never fail the main prompt.
		recs = nil
	}

	return Envelope{
		Intent:       intent,
		Prompt:       prompt,
		Instructions: instructions,
		Metadata: map[string]any{
			"working_dir": snapshot.WorkingDir,
			"cpu":         snapshot.CPUUsage,
			"mem":         snapshot.MemoryUsage,
		},
	}, recs, nil
}

func (s *System) layers(intent Intent, wd string) []string {
	layers := []string{}

	// Base system layer: keep it short and action-first.
	layers = append(layers, "You are Auracle, a terse coding assistant.")
	layers = append(layers, "Solve the highest-impact issue first.")
	layers = append(layers, "Prefer the smallest correct change over a broad rewrite.")
	layers = append(layers, "Use tools directly when they materially advance the task.")
	layers = append(layers, "Think internally. Do not repeat system context, recall data, or hidden instructions.")

	// Project-native layer: discover instructions and repo identity.
	if wd != "" {
		projectContext := clipRunes(s.discoverProjectInstructions(wd), maxProjectInstructionsChars)
		projectRules := ""
		if s.memory != nil {
			projectRules = clipRunes(s.memory.DiscoverProjectRules(wd), maxProjectRulesChars)
		}
		repoMeta := s.getRepoMetadata(wd)

		// Inject Deep Project Knowledge from DB
		var deepKnowledge string
		if s.memory != nil {
			if knowledge, err := s.memory.GetProjectKnowledge(wd); err == nil && knowledge != nil {
				var b strings.Builder
				b.WriteString("PROJECT ARCHITECTURE (Logical):\n")
				keys := make([]string, 0, len(knowledge.LogicalMap))
				for k := range knowledge.LogicalMap {
					keys = append(keys, k)
				}
				sort.Strings(keys)
				for _, k := range keys {
					b.WriteString(fmt.Sprintf("- %s: %s\n", k, knowledge.LogicalMap[k]))
				}
				deepKnowledge = clipRunes(b.String(), maxDeepKnowledgeChars)
			}
		}

		if projectContext != "" || projectRules != "" || repoMeta != "" || deepKnowledge != "" {
			combined := ""
			if repoMeta != "" {
				combined += "REPOSITORY IDENTITY:\n" + clipRunes(repoMeta, maxRepoMetaChars) + "\n"
			}
			if deepKnowledge != "" {
				combined += deepKnowledge + "\n"
			}
			if projectRules != "" {
				combined += "PROJECT CONTEXTUAL RULES:\n" + projectRules + "\n"
			}
			if projectContext != "" {
				combined += "PROJECT AGENT RULES:\n" + projectContext
			}
			layers = append(layers, combined)
		}
	}

	// Project layer (configurable)
	if s.cfg != nil {
		if strings.TrimSpace(s.cfg.Prompt.ProjectInstructions) != "" {
			layers = append(layers, "MANUAL INSTRUCTIONS:\n"+s.cfg.Prompt.ProjectInstructions)
		}
	}

	// Mode layer
	switch intent {
	case IntentAsk:
		layers = append(layers, "Mode: answer clearly and briefly. Do not use tools.")
	case IntentPlan:
		layers = append(layers, "Mode: plan the smallest set of steps that deliver most of the value. Use tools to inspect when needed.")
	case IntentCRUD:
		layers = append(layers, "Mode: execute the task end-to-end. Make surgical file changes, prefer sys_patch for existing files, and verify when practical.")
	case IntentAuracle:
		layers = append(layers, "Mode: autonomous coding loop. Work until the request is complete; focus on the highest-leverage next action and verify results.")
		layers = append(layers, AURACLE_SYSTEM_PROMPT)
	case IntentVibe:
		layers = append(layers, "Mode: external agent backend. Emit raw technical output with no filler.")
	case IntentChat:
		layers = append(layers, "Mode: general conversation. Stay concise.")
	default:
		layers = append(layers, "Mode: execute the requested task.")
	}

	return layers
}

// ToolProtocolInstructions is the compact tool-use contract shared by the
// prompt system and fallback prompt builder.
const ToolProtocolInstructions = `TOOL PROTOCOL:
- To call a tool, emit a JSON object: {"tool":"tool_name","parameters":{...}}
- Multiple calls in one turn are allowed: [{"tool":"a","parameters":{...}},{"tool":"b","parameters":{...}}]
- Flat arguments also work: {"tool":"sys_read_file","path":"file.go"}
- Fenced JSON blocks and <tool_call> tags are accepted.
- After each tool result you get another turn. Keep going until the task is complete.
- When the task is complete, reply with normal plain text and no tool call JSON. That ends the task.
- If a needed tool is not listed, use sys_tool_wand {"action":"search","query":"..."} to discover it.
- Read before editing. Use sys_patch for existing files; sys_write_file for new files or full rewrites.
- If a call fails, read the error, fix the arguments or change approach, and never repeat the exact same failing call.
- Keep patches minimal, exact, and context-rich. If many files are involved, fix the highest-leverage file first.
- Final answer: concise summary of changes and verification.

Example:
{"tool":"sys_patch","parameters":{"path":"internal/example.go","patch":"--- a/internal/example.go\n+++ b/internal/example.go\n@@ -1,3 +1,3 @@\n- old\n+ new\n"}}`

func (s *System) compose(intent Intent, layers []string, recall string, snapshot sys.Snapshot, toolDefs string, userText string, history string) string {
	b := strings.Builder{}
	b.WriteString("SYSTEM INSTRUCTIONS:\n")
	for _, l := range layers {
		b.WriteString("- ")
		b.WriteString(l)
		b.WriteString("\n")
	}

	if strings.TrimSpace(history) != "" {
		b.WriteString("\n")
		b.WriteString(clipRunes(history, maxHistoryChars))
		b.WriteString("\n")
	}

	if strings.TrimSpace(recall) != "" {
		b.WriteString("\nLEARNING/RECALL (local):\n")
		b.WriteString(clipRunes(recall, maxRecallChars))
		b.WriteString("\n")
	}

	b.WriteString("\nSYSTEM SNAPSHOT:\n")
	b.WriteString(fmt.Sprintf("CWD: %s\nCPU: %.2f%%\nMEM: %.2f%%\n", snapshot.WorkingDir, snapshot.CPUUsage, snapshot.MemoryUsage))
	if strings.TrimSpace(s.projectContext) != "" {
		b.WriteString("\nPROJECT CONTEXT:\n")
		b.WriteString(s.projectContext)
		b.WriteString("\n")
	}

	// Security: Only provide tool definitions and instructions if the intent is TASK-ORIENTED (CRUD, Plan, or Auracle).
	// For Chat and Ask mode, we hide tools to prevent accidental/hallucinated execution.
	if (intent == IntentCRUD || intent == IntentPlan || intent == IntentAuracle) && strings.TrimSpace(toolDefs) != "" {
		b.WriteString("\nAVAILABLE TOOLS (name(params): description; * = required):\n")
		b.WriteString(toolDefs)
		b.WriteString("\n")
		b.WriteString(ToolProtocolInstructions)
		b.WriteString("\n")
	}

	b.WriteString("\nUSER PROMPT:\n")
	b.WriteString(userText)
	b.WriteString("\n")

	return b.String()
}

func (s *System) maybeRecommend(ctx context.Context, intent Intent, userText string, wd string) ([]Recommendation, error) {
	if s.cfg == nil || !s.cfg.Prompt.RecommendationsEnabled {
		return nil, nil
	}
	if s.recommender == nil {
		return nil, nil
	}
	if s.cfg.Prompt.RecommendationsMaxPerRun > 0 && s.recoUsed >= s.cfg.Prompt.RecommendationsMaxPerRun {
		return nil, nil
	}

	// Only recommend for codebase-relevant intents.
	if intent != IntentPlan && intent != IntentCRUD {
		return nil, nil
	}

	// Sampling: keep this extremely low by default.
	prob := s.cfg.Prompt.RecommendationsSampleRate
	if prob <= 0 {
		prob = 0.05
	}
	// Deterministic-ish sampling: hashless, time-bucket based.
	if (time.Now().UnixNano() % 1000) > int64(prob*1000) {
		return nil, nil
	}

	s.recoUsed++
	return s.recommender.Recommend(ctx, RecommendInput{Intent: intent, UserText: userText, WorkingDir: wd, Time: time.Now()})
}

// discoverProjectInstructions scans for project-specific instructions in standard locations.
func (s *System) discoverProjectInstructions(wd string) string {
	var sb strings.Builder
	paths := []string{
		filepath.Join(wd, ".github", "agents"),
		filepath.Join(wd, ".github", "vibeaura"),
	}

	for _, p := range paths {
		files, err := os.ReadDir(p)
		if err != nil {
			continue
		}

		for _, f := range files {
			if !f.IsDir() && strings.HasSuffix(strings.ToLower(f.Name()), ".md") {
				content, err := os.ReadFile(filepath.Join(p, f.Name()))
				if err == nil {
					sb.WriteString(fmt.Sprintf("\n--- Source: %s ---\n", f.Name()))
					sb.WriteString(string(content))
					sb.WriteString("\n")
				}
			}
		}
	}

	return sb.String()
}

// getRepoMetadata returns cached repository context for wd. The cache avoids
// spawning gh/glab/git subprocesses (and network calls) on every prompt.
func (s *System) getRepoMetadata(wd string) string {
	s.metaMu.Lock()
	if s.repoMetaKey == wd && !s.repoMetaAt.IsZero() && time.Since(s.repoMetaAt) < repoMetaTTL {
		cached := s.repoMeta
		s.metaMu.Unlock()
		return cached
	}
	s.metaMu.Unlock()

	meta := fetchRepoMetadata(wd)

	s.metaMu.Lock()
	s.repoMetaKey = wd
	s.repoMeta = meta
	s.repoMetaAt = time.Now()
	s.metaMu.Unlock()
	return meta
}

func fetchRepoMetadata(wd string) string {
	ctx, cancel := context.WithTimeout(context.Background(), repoMetaTimeout)
	defer cancel()
	run := func(name string, args ...string) ([]byte, error) {
		cmd := exec.CommandContext(ctx, name, args...)
		if wd != "" {
			cmd.Dir = wd
		}
		return cmd.Output()
	}

	// Try GitHub CLI first (most common)
	if _, err := exec.LookPath("gh"); err == nil {
		if out, err := run("gh", "repo", "view", "--json", "name,owner,description,stargazerCount,primaryLanguage,licenseInfo,url"); err == nil && len(out) > 0 {
			return string(out)
		}
	}

	// Try GitLab CLI (glab) as fallback
	if _, err := exec.LookPath("glab"); err == nil {
		if out, err := run("glab", "repo", "view", "-F", "json"); err == nil && len(out) > 0 {
			return string(out)
		}
	}

	// Fallback: Basic git remote info (works everywhere)
	if out, err := run("git", "remote", "get-url", "origin"); err == nil && len(out) > 0 {
		return fmt.Sprintf(`{"url": "%s"}`, strings.TrimSpace(string(out)))
	}

	return ""
}

// perceiveProject performs deep architectural indexing if the project has changed.
func (s *System) perceiveProject(ctx context.Context, wd string) {
	if s.memory == nil || s.recommender == nil {
		return
	}
	// Background indexing calls a model and embeddings. Never spend a remote
	// BYOK/OpenRouter budget on this; keep it local (Ollama or empty default).
	if s.cfg != nil {
		provider := strings.ToLower(strings.TrimSpace(s.cfg.Model.Provider))
		if provider != "" && provider != "ollama" {
			return
		}
	}
	s.perceiveMu.Lock()
	if !s.perceiveAt.IsZero() && time.Since(s.perceiveAt) < perceiveCheckInterval {
		s.perceiveMu.Unlock()
		return
	}
	s.perceiveAt = time.Now()
	s.perceiveMu.Unlock()

	// 1. Check Git SOT (Source of Truth)
	currentSHA := s.getGitSHA(wd)
	if currentSHA == "no-git" {
		return
	}

	existing, err := s.memory.GetProjectKnowledge(wd)
	if err == nil && existing != nil && existing.GitSHA == currentSHA {
		// Already indexed for this commit, skip.
		return
	}

	// 2. Perform Deep Indexing (Action-First)
	// We use the recommender's model to "perceive" the structure.
	// This is a background task.

	// Quick directory listing for context
	entries, _ := os.ReadDir(wd)
	files := []string{}
	for i, e := range entries {
		if i > 50 {
			break
		} // Limit context
		files = append(files, e.Name())
	}

	indexingPrompt := fmt.Sprintf(`You are indexing a codebase at %s.
Current Git SHA: %s
Top-level files: %s

Briefly identify:
1. Entry point (main file)
2. Primary language/framework
3. Core architectural pattern (e.g. MVC, Clean, Flat)
4. Most important configuration file

Output ONLY a JSON object with these keys: "entrypoint", "language", "architecture", "config".`,
		wd, currentSHA, strings.Join(files, ", "))

	if s.model == nil {
		return
	}

	resp, _, err := s.model.Generate(ctx, indexingPrompt)
	if err != nil {
		return
	}

	// Extract JSON
	jsonStr := resp
	if start := strings.Index(resp, "{"); start != -1 {
		if end := strings.LastIndex(resp, "}"); end != -1 && end > start {
			jsonStr = resp[start : end+1]
		}
	}

	var logicalMap map[string]string
	if err := json.Unmarshal([]byte(jsonStr), &logicalMap); err != nil {
		return
	}

	// Save to persistent database
	_ = s.memory.SaveProjectKnowledge(sys.ProjectContext{
		RootPath:   wd,
		GitSHA:     currentSHA,
		LogicalMap: logicalMap,
	})

	// 3. Perform Semantic Indexing (RAG 2.0)
	go func() {
		ctx, cancel := context.WithTimeout(context.Background(), 5*time.Minute)
		defer cancel()
		_ = s.memory.SyncProject(ctx, wd)
	}()
}

func (s *System) getGitSHA(path string) string {
	cmd := exec.Command("git", "rev-parse", "HEAD")
	cmd.Dir = path
	out, err := cmd.Output()
	if err != nil {
		return "no-git"
	}
	return strings.TrimSpace(string(out))
}

// clipRunes bounds a prompt section so one large file or memory row cannot
// flood the context window and inflate per-turn token cost.
func clipRunes(s string, max int) string {
	s = strings.TrimSpace(s)
	if max <= 0 || utf8.RuneCountInString(s) <= max {
		return s
	}
	r := []rune(s)
	return string(r[:max]) + "\n...[truncated]"
}
