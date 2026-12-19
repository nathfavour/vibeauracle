package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
	"unicode/utf8"

	"github.com/cenkalti/backoff/v4"
	"github.com/nathfavour/vibeauracle/internal/doctor"
	"github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/tooling"
)

const (
	defaultContextBudget       = 16000
	defaultMaxObservationChars = 4000
	defaultMaxConsecutiveErrs  = 8
	defaultMaxRepeats          = 3
	defaultToolTimeoutSeconds  = 120
)

var defaultAgentToolNames = []string{
	"sys_read_file",
	"sys_write_file",
	"sys_edit",
	"sys_patch",
	"fs_list_dir",
	"fs_grep",
	"sys_shell_exec",
	"sys_info",
	"sys_tool_wand",
	"lang_outline",
	"lang_check",
	"tester",
}

type agentLimits struct {
	MaxTurns             int
	ContextBudget        int
	MaxObservationChars  int
	MaxConsecutiveErrors int
	MaxRepeats           int
	ToolTimeout          time.Duration
	MaxTotalTokens       int
}

func (b *Brain) agentLimits() agentLimits {
	limits := agentLimits{
		ContextBudget:        defaultContextBudget,
		MaxObservationChars:  defaultMaxObservationChars,
		MaxConsecutiveErrors: defaultMaxConsecutiveErrs,
		MaxRepeats:           defaultMaxRepeats,
		ToolTimeout:          time.Duration(defaultToolTimeoutSeconds) * time.Second,
	}
	if b == nil || b.config == nil {
		return limits
	}
	a := b.config.Agent
	limits.MaxTurns = a.MaxTurns
	if a.ContextBudget > 0 {
		limits.ContextBudget = a.ContextBudget
	}
	if a.MaxObservationChars > 0 {
		limits.MaxObservationChars = a.MaxObservationChars
	}
	if a.MaxConsecutiveErrors > 0 {
		limits.MaxConsecutiveErrors = a.MaxConsecutiveErrors
	}
	if a.MaxRepeats > 0 {
		limits.MaxRepeats = a.MaxRepeats
	}
	if a.ToolTimeoutSeconds > 0 {
		limits.ToolTimeout = time.Duration(a.ToolTimeoutSeconds) * time.Second
	}
	limits.MaxTotalTokens = a.MaxTotalTokens
	return limits
}

func (b *Brain) agentToolDefinitions(customSubset []string) string {
	if len(customSubset) > 0 {
		return b.tools.GetCompactPromptDefinitions(customSubset)
	}
	seen := make(map[string]bool, len(defaultAgentToolNames))
	subset := make([]string, 0, len(defaultAgentToolNames))
	for _, name := range defaultAgentToolNames {
		if !seen[name] {
			seen[name] = true
			subset = append(subset, name)
		}
	}
	// Keep non-deferred non-MCP extension tools visible. MCP tools stay
	// discoverable through sys_tool_wand search so they cost nothing per turn.
	for _, t := range b.tools.List() {
		m := t.Metadata()
		if m.Source != "system" && !m.Deferred && m.Category != tooling.CategoryMCP && !seen[m.Name] {
			seen[m.Name] = true
			subset = append(subset, m.Name)
		}
	}
	return b.tools.GetCompactPromptDefinitions(subset)
}

type agentTranscriptEntry struct {
	Turn int
	Kind string
	Text string
}

type agentRunState struct {
	turns                int
	entries              []agentTranscriptEntry
	touchedFiles         map[string]struct{}
	toolCalls            int
	toolErrors           int
	consecutiveFailTurns int
	parseFailures        int
	repeatCounts         map[string]int
	totalUsage           model.Usage
	completionReady      bool
	autoFinished         bool
}

func newAgentRunState() *agentRunState {
	return &agentRunState{
		touchedFiles: make(map[string]struct{}),
		repeatCounts: make(map[string]int),
	}
}

func (s *agentRunState) addEntry(turn int, kind, text string) {
	text = strings.TrimSpace(text)
	if text == "" {
		return
	}
	s.entries = append(s.entries, agentTranscriptEntry{Turn: turn, Kind: kind, Text: text})
}

func (s *agentRunState) addUsage(u model.Usage) {
	s.totalUsage.InputTokens += u.InputTokens
	s.totalUsage.OutputTokens += u.OutputTokens
	s.totalUsage.TotalTokens += u.TotalTokens
	s.totalUsage.Cost += u.Cost
}

func usageTokenCount(u model.Usage) int {
	if u.TotalTokens > 0 {
		return u.TotalTokens
	}
	return u.InputTokens + u.OutputTokens
}

func (s *agentRunState) renderState(turn int, limits agentLimits) string {
	var b strings.Builder
	if limits.MaxTurns > 0 {
		fmt.Fprintf(&b, "turn %d/%d ", turn, limits.MaxTurns)
	} else {
		fmt.Fprintf(&b, "turn %d (unlimited; stop when done) ", turn)
	}
	fmt.Fprintf(&b, "tools=%d/%d", s.toolCalls, s.toolErrors)
	if s.consecutiveFailTurns > 0 {
		fmt.Fprintf(&b, " failed_turns=%d", s.consecutiveFailTurns)
	}
	b.WriteString("\n")
	files := sortedFileList(s.touchedFiles)
	if len(files) == 0 {
		b.WriteString("files_changed=none\n")
	} else {
		if len(files) > 8 {
			files = append(files[:8], fmt.Sprintf("+%d more", len(files)-8))
		}
		fmt.Fprintf(&b, "files_changed=%s\n", strings.Join(files, ", "))
	}
	if s.completionReady {
		b.WriteString("tests=passed_after_changes; stop now: no more tools, reply a short plain-text summary.\n")
	}
	b.WriteString("Reply tool JSON to continue, or plain text (no JSON) to finish. Never repeat a failed/identical call.\n")
	return b.String()
}

func (s *agentRunState) finishSummary() string {
	files := sortedFileList(s.touchedFiles)
	if len(files) > 0 {
		return fmt.Sprintf("Done. Tests passed. Changed: %s.", strings.Join(files, ", "))
	}
	return "Done. Tests passed."
}

func (s *agentRunState) renderPrompt(base string, turn int, limits agentLimits) string {
	stateBlock := s.renderState(turn, limits)
	budget := limits.ContextBudget
	if budget <= 0 {
		budget = defaultContextBudget
	}
	overhead := utf8.RuneCountInString(base) + utf8.RuneCountInString(stateBlock) +
		len("\n\nAGENT STATE:\n\n\nTRANSCRIPT:\n") + 240
	available := budget - overhead
	if available < 600 {
		available = 600
	}

	var selected []string
	used := 0
	skipped := 0
	for i := len(s.entries) - 1; i >= 0; i-- {
		line := formatTranscriptEntry(s.entries[i])
		lineLen := utf8.RuneCountInString(line)
		if used+lineLen > available {
			if len(selected) == 0 {
				truncated := truncateMiddleRunes(line, available)
				selected = append(selected, truncated)
				used += utf8.RuneCountInString(truncated)
			}
			skipped = i + 1
			break
		}
		selected = append(selected, line)
		used += lineLen
	}
	for i, j := 0, len(selected)-1; i < j; i, j = i+1, j-1 {
		selected[i], selected[j] = selected[j], selected[i]
	}

	var b strings.Builder
	b.WriteString(base)
	b.WriteString("\n\nAGENT STATE:\n")
	b.WriteString(stateBlock)
	if skipped > 0 {
		fmt.Fprintf(&b, "compacted_steps=%s\n", summarizeCompacted(s.entries[:skipped]))
	}
	b.WriteString("\n\nTRANSCRIPT:\n")
	if skipped > 0 {
		fmt.Fprintf(&b, "(Compacted %d older entries; see AGENT STATE summary.)\n", skipped)
	}
	if len(selected) == 0 {
		b.WriteString("(No tool calls yet.)\n")
	} else {
		b.WriteString(strings.Join(selected, "\n"))
		b.WriteString("\n")
	}
	return b.String()
}

func formatTranscriptEntry(e agentTranscriptEntry) string {
	kind := e.Kind
	if kind == "" {
		kind = "note"
	}
	return fmt.Sprintf("[turn %d %s] %s", e.Turn, kind, e.Text)
}

// summarizeCompacted condenses dropped transcript entries into a tiny tool-use
// summary so the model retains progress awareness without the full text.
func summarizeCompacted(entries []agentTranscriptEntry) string {
	counts := make(map[string]int)
	total := 0
	for _, e := range entries {
		if e.Kind != "observation" && e.Kind != "error" {
			continue
		}
		label := e.Text
		if i := strings.Index(label, " -> "); i > 0 {
			label = label[:i]
		}
		label = strings.TrimSpace(label)
		if label == "" {
			label = "tool"
		}
		counts[label]++
		total++
	}
	if total == 0 {
		return "none"
	}
	type kv struct {
		name  string
		count int
	}
	items := make([]kv, 0, len(counts))
	for name, count := range counts {
		items = append(items, kv{name: name, count: count})
	}
	sort.Slice(items, func(i, j int) bool {
		if items[i].count == items[j].count {
			return items[i].name < items[j].name
		}
		return items[i].count > items[j].count
	})
	if len(items) > 5 {
		items = items[:5]
	}
	parts := make([]string, 0, len(items))
	for _, it := range items {
		parts = append(parts, fmt.Sprintf("%s×%d", it.name, it.count))
	}
	return fmt.Sprintf("%d steps (%s)", total, strings.Join(parts, ", "))
}

func newAgentBackoff() backoff.BackOff {
	b := backoff.NewExponentialBackOff()
	b.InitialInterval = 400 * time.Millisecond
	b.RandomizationFactor = 0.25
	b.Multiplier = 1.6
	b.MaxInterval = 5 * time.Second
	b.MaxElapsedTime = 45 * time.Second
	return b
}

func (b *Brain) generateAgentTurn(ctx context.Context, activeModel *model.Model, promptText string, silent bool) (model.GeneratedResponse, error) {
	var gen model.GeneratedResponse
	err := backoff.Retry(func() error {
		g, err := activeModel.Provider().Generate(ctx, promptText)
		if err != nil {
			if ctx.Err() != nil || !model.IsRetryable(err) {
				return backoff.Permanent(err)
			}
			if !silent {
				tooling.ReportStatus("⏳", "retry", fmt.Sprintf("Retrying thinking... (%v)", err))
			}
			return err
		}
		gen = g
		return nil
	}, backoff.WithContext(newAgentBackoff(), ctx))
	return gen, err
}

type agentRunParams struct {
	activeModel *model.Model
	session     *tooling.Session
	sessionID   string
	req         Request
	basePrompt  string
	intent      prompt.Intent
	silent      bool
	recs        []prompt.Recommendation
}

func (b *Brain) runAgent(ctx context.Context, p agentRunParams) (Response, error) {
	limits := b.agentLimits()
	basePrompt := fitBasePrompt(p.basePrompt, limits.ContextBudget)
	state := newAgentRunState()
	var fullResponse strings.Builder
	var fullReasoning strings.Builder
	var promptCharsTotal, promptCharsLast int

	emitState := func(phase string, active bool, stopped string) {
		if b.OnAgentState == nil {
			return
		}
		b.OnAgentState(AgentState{
			Active:        active,
			Phase:         phase,
			Turn:          state.turns,
			ToolCalls:     state.toolCalls,
			ToolErrors:    state.toolErrors,
			FilesChanged:  sortedFileList(state.touchedFiles),
			StoppedReason: stopped,
			Usage:         state.totalUsage,
		})
	}

	finalize := func(stopReason string) Response {
		finalContent := fullResponse.String()
		if stopReason != "" {
			if finalContent != "" {
				finalContent += "\n\n"
			}
			finalContent += fmt.Sprintf("(Stopped: %s)", stopReason)
		}
		metadata := map[string]interface{}{
			"recommendations":    p.recs,
			"usage":              state.totalUsage,
			"agent_turns":        state.turns,
			"tool_calls":         state.toolCalls,
			"tool_errors":        state.toolErrors,
			"parse_failures":     state.parseFailures,
			"files_changed":      sortedFileList(state.touchedFiles),
			"stopped_reason":     stopReason,
			"auto_finished":      state.autoFinished,
			"base_prompt_chars":  utf8.RuneCountInString(basePrompt),
			"prompt_chars_last":  promptCharsLast,
			"prompt_chars_total": promptCharsTotal,
		}
		if p.session != nil {
			threadMeta := map[string]interface{}{
				"prompt_intent":    p.intent,
				"recommendations":  p.recs,
				"response_raw_len": len(finalContent),
				"usage":            state.totalUsage,
				"reasoning":        fullReasoning.String(),
				"agent_turns":      state.turns,
				"files_changed":    sortedFileList(state.touchedFiles),
				"stopped_reason":   stopReason,
			}
			p.session.AddThread(&tooling.Thread{
				ID:       p.req.ID,
				Prompt:   p.req.Content,
				Response: finalContent,
				Metadata: threadMeta,
			})
		}
		if b.memory != nil {
			_ = b.memory.Store(p.req.ID, finalContent)
		}
		if b.memory != nil && p.session != nil && p.sessionID != "" {
			_ = b.StoreState(p.sessionID+"_obj", p.session)
		}
		if !p.silent {
			if stopReason == "" {
				tooling.ReportStatus("✅", "done", "Task complete")
			} else {
				tooling.ReportStatus("⚠️", "limit", stopReason)
			}
		}
		if stopReason != "" {
			doctor.Send("brain", "warning", "Agent stopped", map[string]any{"reason": stopReason, "turns": state.turns})
		}
		phase := "done"
		if stopReason != "" {
			phase = "stopped"
		}
		emitState(phase, false, stopReason)
		return Response{
			Content:   finalContent,
			Reasoning: fullReasoning.String(),
			Metadata:  metadata,
		}
	}

	for turn := 1; ; turn++ {
		if limits.MaxTurns > 0 && turn > limits.MaxTurns {
			return finalize(fmt.Sprintf("agent turn limit reached (%d)", limits.MaxTurns)), nil
		}
		if limits.MaxTotalTokens > 0 && usageTokenCount(state.totalUsage) >= limits.MaxTotalTokens {
			return finalize(fmt.Sprintf("token budget reached (%d)", limits.MaxTotalTokens)), nil
		}
		state.turns = turn
		emitState("thinking", true, "")
		if !p.silent {
			if limits.MaxTurns > 0 {
				tooling.ReportStatus("🔄", "loop", fmt.Sprintf("Turn %d/%d: Thinking...", turn, limits.MaxTurns))
			} else {
				tooling.ReportStatus("🔄", "loop", fmt.Sprintf("Turn %d: Thinking...", turn))
			}
		}

		turnPrompt := state.renderPrompt(basePrompt, turn, limits)
		promptCharsLast = utf8.RuneCountInString(turnPrompt)
		promptCharsTotal += promptCharsLast
		gen, err := b.generateAgentTurn(ctx, p.activeModel, turnPrompt, p.silent)
		if err != nil {
			if !p.silent {
				tooling.ReportStatus("❌", "error", fmt.Sprintf("Model error: %v", err))
			}
			doctor.Send("brain", "error", "Generation failed", map[string]any{"error": err.Error(), "turn": turn})
			emitState("error", false, err.Error())
			return Response{}, fmt.Errorf("generating response: %w", err)
		}

		usage := gen.Usage
		if usage.TotalTokens == 0 {
			usage.TotalTokens = usage.InputTokens + usage.OutputTokens
		}
		state.addUsage(usage)

		reasoning := gen.Reasoning
		if reasoning == "" {
			reasoning = ExtractReasoning(gen.Content)
		}
		if reasoning != "" {
			if fullReasoning.Len() > 0 {
				fullReasoning.WriteString("\n\n")
			}
			fullReasoning.WriteString(reasoning)
		}

		parsed := ParseToolCalls(gen.Content)
		cleanResp := CleanResponseWithParsed(gen.Content, parsed)
		if cleanResp != "" {
			if fullResponse.Len() > 0 {
				fullResponse.WriteString("\n\n")
			}
			fullResponse.WriteString(cleanResp)
		}

		preview := cleanResp
		if preview == "" {
			switch {
			case len(parsed.Errors) > 0:
				preview = "Tool JSON error: " + parsed.Errors[0]
			case strings.TrimSpace(gen.Content) == "":
				preview = "(empty response)"
			default:
				preview = "Executing tools..."
			}
		}
		preview = truncateMiddleRunes(preview, 100)
		if !p.silent {
			tooling.ReportStatus("💬", "response", preview)
		}

		// Once verification has passed after the latest changes, a model that
		// keeps emitting read-only/verification calls is looping, not progressing.
		if len(parsed.Calls) > 0 && state.completionReady && allPostVerifySafeCalls(parsed.Calls) {
			if fullResponse.Len() == 0 {
				fullResponse.WriteString(state.finishSummary())
			}
			state.autoFinished = true
			return finalize(""), nil
		}

		// Plain text with no tool calls finishes the task.
		if len(parsed.Calls) == 0 && len(parsed.Errors) == 0 {
			if state.completionReady && cleanResp == "" {
				if fullResponse.Len() == 0 {
					fullResponse.WriteString(state.finishSummary())
				}
				state.autoFinished = true
				return finalize(""), nil
			}
			if cleanResp == "" && strings.TrimSpace(gen.Content) == "" {
				state.consecutiveFailTurns++
				state.addEntry(turn, "error", "Assistant returned an empty response. Continue the task with a tool call or provide a final plain-text answer.")
				if limits.MaxConsecutiveErrors > 0 && state.consecutiveFailTurns >= limits.MaxConsecutiveErrors {
					return finalize(fmt.Sprintf("%d consecutive failed turns", state.consecutiveFailTurns)), nil
				}
				continue
			}
			if cleanResp == "" && len(state.entries) > 0 {
				// A thought-only turn does not finish an in-progress task.
				state.consecutiveFailTurns++
				state.addEntry(turn, "error", "Assistant produced no visible answer or tool call. Continue with a tool call or a plain-text final answer.")
				if limits.MaxConsecutiveErrors > 0 && state.consecutiveFailTurns >= limits.MaxConsecutiveErrors {
					return finalize(fmt.Sprintf("%d consecutive failed turns", state.consecutiveFailTurns)), nil
				}
				continue
			}
			return finalize(""), nil
		}

		// Parse errors without any parsed calls: feed the error back for repair.
		if len(parsed.Calls) == 0 {
			state.parseFailures++
			state.consecutiveFailTurns++
			for _, perr := range parsed.Errors {
				state.addEntry(turn, "error", fmt.Sprintf("Tool call JSON error: %s. Emit valid JSON like {\"tool\":\"name\",\"parameters\":{...}}, or answer in plain text if done.", perr))
			}
			if limits.MaxConsecutiveErrors > 0 && state.consecutiveFailTurns >= limits.MaxConsecutiveErrors {
				return finalize(fmt.Sprintf("%d consecutive failed turns", state.consecutiveFailTurns)), nil
			}
			continue
		}

		if cleanResp != "" {
			state.addEntry(turn, "assistant", truncateMiddleRunes(cleanResp, 1500))
		}
		for _, perr := range parsed.Errors {
			state.parseFailures++
			state.addEntry(turn, "error", "Tool call JSON error: "+perr)
		}

		emitState("executing", true, "")
		outcomes, interventionErr := b.executeParsedCalls(ctx, parsed.Calls, p.intent, p.silent, limits)
		if interventionErr != nil {
			if !p.silent {
				tooling.ReportStatus("⚠️", "intervention", "User approval required")
			}
			emitState("awaiting", false, "intervention required")
			return Response{}, interventionErr
		}
		if ctx.Err() != nil {
			emitState("canceled", false, ctx.Err().Error())
			return Response{}, ctx.Err()
		}

		anySuccess := false
		executedCount := 0
		allFailed := true
		capSkipped := 0
		var repeatWarning bool
		var repeatHalt bool
		var stepObs strings.Builder
		for _, o := range outcomes {
			if o.Skipped {
				if o.CapSkipped {
					capSkipped++
				}
				continue
			}
			executedCount++
			state.toolCalls++
			if o.Success {
				anySuccess = true
				allFailed = false
			} else {
				state.toolErrors++
			}
			if o.Verifier {
				state.completionReady = o.Success && !noTestsDetected(o.Observation)
			}
			if o.Success && o.Mutating {
				state.completionReady = false
			}
			label := o.ResolvedName
			if label == "" {
				label = o.Tool
			}
			obs := truncateMiddleRunes(o.Observation, limits.MaxObservationChars)
			kind := "observation"
			if !o.Success {
				kind = "error"
			}
			isRepeat := false
			if limits.MaxRepeats > 0 && o.ArgsDigest != "" {
				sig := label + "|" + o.ArgsDigest + "|" + hashBytes([]byte(o.Observation))
				state.repeatCounts[sig]++
				count := state.repeatCounts[sig]
				if count >= 2 {
					isRepeat = true
				}
				if count == limits.MaxRepeats {
					repeatWarning = true
				} else if count > limits.MaxRepeats {
					repeatHalt = true
				}
			}
			entryObs := obs
			if isRepeat {
				entryObs = "(identical call; result unchanged from earlier observation)"
			}
			state.addEntry(turn, kind, fmt.Sprintf("%s -> %s", label, entryObs))
			if stepObs.Len() > 0 {
				stepObs.WriteString("\n")
			}
			stepObs.WriteString(fmt.Sprintf("[%s]: %s", label, obs))
			for _, artifact := range o.Artifacts {
				if strings.TrimSpace(artifact) != "" {
					state.touchedFiles[artifact] = struct{}{}
				}
			}
		}

		if capSkipped > 0 {
			state.addEntry(turn, "warning", fmt.Sprintf("Ignored %d extra tool calls (limit %d per response); batch fewer next turn.", capSkipped, maxUniqueToolCallsPerResponse))
		}
		if anySuccess {
			state.consecutiveFailTurns = 0
		} else if executedCount > 0 && allFailed {
			state.consecutiveFailTurns++
		}
		if repeatWarning {
			state.addEntry(turn, "warning", "Identical tool call produced the same result again. Do not repeat it; change approach or finish with plain text.")
		}
		if b.memory != nil {
			_ = b.memory.Store(fmt.Sprintf("%s_step_%d", p.req.ID, turn), stepObs.String())
		}
		emitState("observing", true, "")
		if repeatHalt {
			return finalize("repeated identical tool calls without progress"), nil
		}
		if limits.MaxConsecutiveErrors > 0 && state.consecutiveFailTurns >= limits.MaxConsecutiveErrors {
			return finalize(fmt.Sprintf("%d consecutive failed turns", state.consecutiveFailTurns)), nil
		}
	}
}

func fitBasePrompt(base string, contextBudget int) string {
	if contextBudget <= 0 {
		contextBudget = defaultContextBudget
	}
	maxBase := contextBudget - 1400
	if maxBase < 1000 {
		maxBase = 1000
	}
	if utf8.RuneCountInString(base) <= maxBase {
		return base
	}
	return truncateMiddleRunes(base, maxBase)
}

func truncateMiddleRunes(s string, max int) string {
	if max <= 0 {
		return s
	}
	r := []rune(s)
	if len(r) <= max {
		return s
	}
	if max < 40 {
		return string(r[:max]) + "..."
	}
	head := max * 3 / 5
	tail := max - head
	omitted := len(r) - head - tail
	return string(r[:head]) + fmt.Sprintf("\n... [truncated %d chars] ...\n", omitted) + string(r[len(r)-tail:])
}

func sortedFileList(set map[string]struct{}) []string {
	if len(set) == 0 {
		return []string{}
	}
	files := make([]string, 0, len(set))
	for f := range set {
		files = append(files, f)
	}
	sort.Strings(files)
	return files
}

func normalizedAgentToolName(name string) string {
	lower := strings.ToLower(strings.TrimSpace(strings.Trim(name, "`\"' ")))
	if target, ok := toolAliases[lower]; ok {
		return target
	}
	canon := canonicalToolName(name)
	if target, ok := toolAliases[canon]; ok {
		return target
	}
	return canon
}

func extractShellCommand(args json.RawMessage) string {
	var in struct {
		Command string `json:"command"`
	}
	if len(args) > 0 && json.Unmarshal(args, &in) == nil {
		return in.Command
	}
	return ""
}

var verificationCommandPrefixes = []string{
	"go test", "go vet", "npm test", "npm run test", "pnpm test", "pnpm run test",
	"yarn test", "cargo test", "cargo check", "pytest", "python -m pytest",
	"python3 -m pytest", "node --test", "vitest", "npx vitest", "jest", "npx jest",
	"bun test", "deno test", "tsc", "npx tsc", "mvn test", "gradle test", "dotnet test",
}

var readOnlyCommandPrefixes = []string{
	"ls", "pwd", "cat ", "head ", "tail ", "grep ", "rg ", "find ", "wc ",
	"stat ", "file ", "tree", "git status", "git diff", "git log", "git show",
	"git branch", "go version", "go env", "node -v", "npm ls", "cargo metadata",
}

func shellCommandSegments(cmd string) []string {
	parts := strings.FieldsFunc(strings.ToLower(strings.TrimSpace(cmd)), func(r rune) bool {
		return r == '&' || r == ';' || r == '|' || r == '\n'
	})
	var out []string
	for _, p := range parts {
		if p = strings.TrimSpace(p); p != "" {
			out = append(out, p)
		}
	}
	return out
}

func isTestSegment(seg string) bool {
	for _, p := range verificationCommandPrefixes {
		if seg == p || strings.HasPrefix(seg, p+" ") || strings.HasPrefix(seg, p+"\t") {
			return true
		}
	}
	return false
}

func isReadOnlySegment(seg string) bool {
	if isTestSegment(seg) || strings.HasPrefix(seg, "cd ") {
		return true
	}
	for _, p := range readOnlyCommandPrefixes {
		if strings.HasSuffix(p, " ") {
			if strings.HasPrefix(seg, p) {
				return true
			}
		} else if seg == p || strings.HasPrefix(seg, p+" ") {
			return true
		}
	}
	return false
}

func looksLikeVerificationCommand(cmd string) bool {
	segs := shellCommandSegments(cmd)
	if len(segs) == 0 {
		return false
	}
	sawTest := false
	for _, seg := range segs {
		if strings.HasPrefix(seg, "cd ") {
			continue
		}
		if !isTestSegment(seg) {
			return false
		}
		sawTest = true
	}
	return sawTest
}

func looksLikeReadOnlyShell(cmd string) bool {
	segs := shellCommandSegments(cmd)
	if len(segs) == 0 {
		return false
	}
	for _, seg := range segs {
		if !isReadOnlySegment(seg) {
			return false
		}
	}
	return true
}

func isVerificationToolCall(name string, args json.RawMessage) bool {
	n := normalizedAgentToolName(name)
	if n == "tester" {
		return true
	}
	if n == "sys_shell_exec" {
		return looksLikeVerificationCommand(extractShellCommand(args))
	}
	return false
}

func isMutatingToolCall(name string, args json.RawMessage) bool {
	n := normalizedAgentToolName(name)
	switch n {
	case "sys_edit", "sys_patch", "sys_write_file", "scm_add", "scm_commit":
		return true
	case "sys_shell_exec":
		return !looksLikeReadOnlyShell(extractShellCommand(args))
	}
	return false
}

func isPostVerifySafeCall(call ParsedToolCall) bool {
	if call.ArgErr != "" {
		return false
	}
	n := normalizedAgentToolName(call.Tool)
	switch n {
	case "sys_read_file", "fs_list_dir", "fs_grep", "fs_stat", "sys_info",
		"tester", "lang_outline", "lang_index", "lang_check", "lang_detect", "scm_status":
		return true
	}
	if strings.HasPrefix(n, "lsp_") || strings.HasPrefix(n, "lang_") {
		return true
	}
	if n == "sys_shell_exec" {
		return looksLikeReadOnlyShell(extractShellCommand(call.Args))
	}
	return false
}

func allPostVerifySafeCalls(calls []ParsedToolCall) bool {
	if len(calls) == 0 {
		return false
	}
	for _, call := range calls {
		if !isPostVerifySafeCall(call) {
			return false
		}
	}
	return true
}

func noTestsDetected(observation string) bool {
	lower := strings.ToLower(observation)
	for _, marker := range []string{"[no test files]", "no test files", "no tests ran", "no tests found", "0 tests"} {
		if strings.Contains(lower, marker) {
			return true
		}
	}
	return false
}
