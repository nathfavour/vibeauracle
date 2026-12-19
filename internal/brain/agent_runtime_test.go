package brain

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"
	"sync"
	"testing"
	"time"
	"unicode/utf8"

	"github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/nathfavour/vibeauracle/tooling"
)

type scriptedProvider struct {
	mu        sync.Mutex
	responses []model.GeneratedResponse
	prompts   []string
	fallback  string
}

func (p *scriptedProvider) Generate(ctx context.Context, promptText string) (model.GeneratedResponse, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.prompts = append(p.prompts, promptText)
	if len(p.responses) > 0 {
		resp := p.responses[0]
		p.responses = p.responses[1:]
		return resp, nil
	}
	text := p.fallback
	if text == "" {
		text = "Done."
	}
	return model.GeneratedResponse{Content: text, Usage: model.Usage{TotalTokens: 1}}, nil
}

func (p *scriptedProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	return nil, nil
}
func (p *scriptedProvider) ListModels(ctx context.Context) ([]string, error) { return nil, nil }
func (p *scriptedProvider) Name() string                                     { return "scripted" }
func (p *scriptedProvider) SetUsageCallback(cb func(model.Usage))            {}
func (p *scriptedProvider) SetStreamCallbacks(onDelta, onDone func(string))  {}

type fakeTool struct {
	meta tooling.ToolMetadata
	run  func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error)
}

func (f *fakeTool) Metadata() tooling.ToolMetadata { return f.meta }
func (f *fakeTool) Execute(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
	if f.run != nil {
		return f.run(ctx, args)
	}
	return &tooling.ToolResult{Content: "ok", Status: "success"}, nil
}

func probeTool(run func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error)) tooling.Tool {
	return &fakeTool{
		meta: tooling.ToolMetadata{
			Name:       "probe",
			Source:     "system",
			Parameters: json.RawMessage(`{"type":"object","properties":{"value":{"type":"string"}},"required":["value"]}`),
		},
		run: run,
	}
}

func runtimeTestBrain(tools ...tooling.Tool) *Brain {
	reg := tooling.NewRegistry()
	for _, t := range tools {
		reg.Register(t)
	}
	cfg := &sys.Config{}
	cfg.Agent.MaxTurns = 0
	cfg.Agent.ContextBudget = 24000
	cfg.Agent.MaxObservationChars = 12000
	cfg.Agent.MaxConsecutiveErrors = 8
	cfg.Agent.MaxRepeats = 3
	cfg.Agent.ToolTimeoutSeconds = 5
	return &Brain{tools: reg, config: cfg}
}

func runScripted(t *testing.T, b *Brain, p *scriptedProvider, base string) Response {
	t.Helper()
	resp, err := b.runAgent(context.Background(), agentRunParams{
		activeModel: model.New(p),
		req:         Request{ID: "test-req", Content: "test"},
		basePrompt:  base,
		silent:      true,
	})
	if err != nil {
		t.Fatalf("runAgent error: %v", err)
	}
	return resp
}

func TestDefaultAgentLimits(t *testing.T) {
	b := &Brain{config: &sys.Config{}}
	limits := b.agentLimits()
	if limits.ContextBudget != 16000 || limits.MaxObservationChars != 4000 {
		t.Fatalf("unexpected default budgets: context=%d observation=%d", limits.ContextBudget, limits.MaxObservationChars)
	}
}

func TestRunAgentUnlimitedTurns(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	p := &scriptedProvider{fallback: "All done."}
	for i := 1; i <= 12; i++ {
		p.responses = append(p.responses, model.GeneratedResponse{
			Content: fmt.Sprintf(`{"tool":"probe","parameters":{"value":"step-%d"}}`, i),
			Usage:   model.Usage{TotalTokens: 5},
		})
	}

	resp := runScripted(t, b, p, "base prompt")
	if resp.Content != "All done." {
		t.Fatalf("content = %q", resp.Content)
	}
	if got := resp.Metadata["agent_turns"]; got != 13 {
		t.Fatalf("agent_turns = %v, want 13", got)
	}
	if got := resp.Metadata["tool_calls"]; got != 12 {
		t.Fatalf("tool_calls = %v, want 12", got)
	}
	if len(p.prompts) != 13 {
		t.Fatalf("provider calls = %d, want 13", len(p.prompts))
	}
	if !strings.Contains(p.prompts[0], "AGENT STATE") || !strings.Contains(p.prompts[12], "turn 13 (unlimited") {
		t.Fatalf("prompts missing runtime state")
	}
}

func TestRunAgentRepeatWarningAndHalt(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	b.config.Agent.MaxRepeats = 2
	p := &scriptedProvider{fallback: `{"tool":"probe","parameters":{"value":"same"}}`}

	resp := runScripted(t, b, p, "base")
	reason, _ := resp.Metadata["stopped_reason"].(string)
	if !strings.Contains(reason, "repeated identical tool calls") {
		t.Fatalf("stopped_reason = %q", reason)
	}
	if got := resp.Metadata["agent_turns"]; got != 3 {
		t.Fatalf("agent_turns = %v, want 3", got)
	}
	if !strings.Contains(resp.Content, "(Stopped: repeated identical tool calls") {
		t.Fatalf("content = %q", resp.Content)
	}
	if len(p.prompts) < 3 || !strings.Contains(p.prompts[2], "Identical tool call") {
		t.Fatalf("repeat warning was not fed back to model")
	}
}

func TestRunAgentConsecutiveErrorsHalt(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	b.config.Agent.MaxConsecutiveErrors = 2
	p := &scriptedProvider{fallback: `{"tool":"does_not_exist","parameters":{}}`}

	resp := runScripted(t, b, p, "base")
	reason, _ := resp.Metadata["stopped_reason"].(string)
	if !strings.Contains(reason, "2 consecutive failed turns") {
		t.Fatalf("stopped_reason = %q", reason)
	}
	if got := resp.Metadata["agent_turns"]; got != 2 {
		t.Fatalf("agent_turns = %v, want 2", got)
	}
	if !strings.Contains(p.prompts[1], "unknown tool") {
		t.Fatalf("tool error feedback missing from prompt")
	}
}

func TestRunAgentParseErrorFeedback(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	p := &scriptedProvider{responses: []model.GeneratedResponse{
		{Content: "```json\n{\"tool\": \"probe\", \"parameters\": {]}\n```"},
		{Content: `{"tool":"probe","parameters":{"value":"ok"}}`},
	}}
	p.fallback = "Done."
	b.config.Agent.MaxConsecutiveErrors = 2

	resp := runScripted(t, b, p, "base")
	if resp.Content != "Done." {
		t.Fatalf("content = %q", resp.Content)
	}
	if got := resp.Metadata["agent_turns"]; got != 3 {
		t.Fatalf("agent_turns = %v, want 3", got)
	}
	if !strings.Contains(p.prompts[1], "Tool call JSON error") {
		t.Fatalf("parse error feedback missing from prompt: %q", p.prompts[1])
	}
}

func TestRunAgentContextCompactionAndObservationCap(t *testing.T) {
	b := runtimeTestBrain(probeTool(func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
		var in struct {
			Value string `json:"value"`
		}
		_ = json.Unmarshal(args, &in)
		return &tooling.ToolResult{
			Content: in.Value + strings.Repeat("x", 4000),
			Status:  "success",
		}, nil
	}))
	b.config.Agent.ContextBudget = 1400
	b.config.Agent.MaxObservationChars = 300
	p := &scriptedProvider{fallback: "Done."}
	for i := 1; i <= 6; i++ {
		marker := fmt.Sprintf("step-%d", i)
		if i == 1 {
			marker = "EARLY_MARKER"
		}
		p.responses = append(p.responses, model.GeneratedResponse{
			Content: fmt.Sprintf(`{"tool":"probe","parameters":{"value":"%s"}}`, marker),
		})
	}

	runScripted(t, b, p, "base prompt")
	last := p.prompts[len(p.prompts)-1]
	if utf8.RuneCountInString(last) > 1400 {
		t.Fatalf("prompt length %d exceeds budget", utf8.RuneCountInString(last))
	}
	if !strings.Contains(last, "(Compacted") {
		t.Fatalf("expected compaction notice in prompt")
	}
	if !strings.Contains(last, "compacted_steps=") || !strings.Contains(last, "probe×") {
		t.Fatalf("expected compacted step summary in prompt: %q", last)
	}
	if strings.Contains(last, "EARLY_MARKER") {
		t.Fatalf("oldest entry should have been compacted out")
	}
	if !strings.Contains(last, "truncated") {
		t.Fatalf("expected observation truncation marker")
	}
}

func TestRunAgentTurnAndTokenBudgets(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	b.config.Agent.MaxTurns = 2
	p := &scriptedProvider{fallback: `{"tool":"probe","parameters":{"value":"same"}}`}
	resp := runScripted(t, b, p, "base")
	reason, _ := resp.Metadata["stopped_reason"].(string)
	if !strings.Contains(reason, "turn limit reached (2)") {
		t.Fatalf("stopped_reason = %q", reason)
	}

	b2 := runtimeTestBrain(probeTool(nil))
	b2.config.Agent.MaxTotalTokens = 10
	p2 := &scriptedProvider{responses: []model.GeneratedResponse{
		{Content: `{"tool":"probe","parameters":{"value":"a"}}`, Usage: model.Usage{TotalTokens: 10}},
	}}
	resp2 := runScripted(t, b2, p2, "base")
	reason2, _ := resp2.Metadata["stopped_reason"].(string)
	if !strings.Contains(reason2, "token budget reached (10)") {
		t.Fatalf("stopped_reason = %q", reason2)
	}
	if len(p2.prompts) != 1 {
		t.Fatalf("provider calls = %d, want 1", len(p2.prompts))
	}
}

func TestRunAgentEmitsMachineState(t *testing.T) {
	b := runtimeTestBrain(probeTool(func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
		return &tooling.ToolResult{Content: "ok", Status: "success", Artifacts: []string{"out.txt"}}, nil
	}))
	var states []AgentState
	b.OnAgentState = func(s AgentState) {
		states = append(states, s)
	}
	p := &scriptedProvider{responses: []model.GeneratedResponse{
		{Content: `{"tool":"probe","parameters":{"value":"x"}}`},
	}}
	p.fallback = "Done."

	runScripted(t, b, p, "base")
	if len(states) < 4 {
		t.Fatalf("expected runtime state emissions, got %d", len(states))
	}
	if !states[0].Active || states[0].Phase != "thinking" || states[0].Turn != 1 {
		t.Fatalf("first state = %+v", states[0])
	}
	sawTool := false
	for _, s := range states {
		if s.ToolCalls == 1 && len(s.FilesChanged) == 1 && s.FilesChanged[0] == "out.txt" {
			sawTool = true
		}
	}
	if !sawTool {
		t.Fatalf("missing tool/file state in %+v", states)
	}
	last := states[len(states)-1]
	if last.Active || last.Phase != "done" || last.Turn != 2 || last.ToolCalls != 1 {
		t.Fatalf("last state = %+v", last)
	}
}

func TestRunAgentToolTimeout(t *testing.T) {
	b := runtimeTestBrain(probeTool(func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
		<-ctx.Done()
		return nil, ctx.Err()
	}))
	b.config.Agent.ToolTimeoutSeconds = 1
	limits := b.agentLimits()
	limits.ToolTimeout = 20 * time.Millisecond
	outcomes, err := b.executeParsedCalls(context.Background(), []ParsedToolCall{{
		Tool: "probe",
		Args: json.RawMessage(`{"value":"slow"}`),
	}}, "", true, limits)
	if err != nil {
		t.Fatalf("executeParsedCalls error: %v", err)
	}
	if len(outcomes) != 1 || outcomes[0].Success {
		t.Fatalf("unexpected outcomes: %+v", outcomes)
	}
	if !strings.Contains(outcomes[0].Observation, "timed out after 20ms") {
		t.Fatalf("observation = %q", outcomes[0].Observation)
	}
}

func TestFitBasePromptBounds(t *testing.T) {
	big := "HEAD " + strings.Repeat("x", 50000) + " TAIL"
	got := fitBasePrompt(big, 2000)
	if !strings.HasPrefix(got, "HEAD") || !strings.HasSuffix(got, "TAIL") {
		t.Fatalf("edges were not preserved: %q ... %q", got[:10], got[len(got)-10:])
	}
	if !strings.Contains(got, "truncated") {
		t.Fatalf("expected truncation marker")
	}
	if n := utf8.RuneCountInString(got); n > 1100 {
		t.Fatalf("fitted base length %d exceeds bound", n)
	}
}

type failingProvider struct {
	scriptedProvider
	calls int
	err   error
}

func (p *failingProvider) Generate(ctx context.Context, promptText string) (model.GeneratedResponse, error) {
	p.calls++
	return model.GeneratedResponse{}, p.err
}

func TestGenerateAgentTurnSkipsNonRetryable(t *testing.T) {
	p := &failingProvider{err: &model.APIError{Provider: "byok", Operation: "generate", StatusCode: 401, Message: "invalid key"}}
	b := &Brain{config: &sys.Config{}}
	_, err := b.generateAgentTurn(context.Background(), model.New(p), "prompt", true)
	if err == nil {
		t.Fatal("expected error")
	}
	if p.calls != 1 {
		t.Fatalf("calls = %d, want 1", p.calls)
	}
}

func TestRunAgentAutoFinishesAfterVerification(t *testing.T) {
	tester := &fakeTool{
		meta: tooling.ToolMetadata{Name: "tester", Source: "system"},
		run: func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
			return &tooling.ToolResult{Content: "PASS", Status: "success"}, nil
		},
	}
	readerCalls := 0
	reader := &fakeTool{
		meta: tooling.ToolMetadata{Name: "sys_read_file", Source: "system"},
		run: func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
			readerCalls++
			return &tooling.ToolResult{Content: "content", Status: "success"}, nil
		},
	}
	b := runtimeTestBrain(tester, reader)
	p := &scriptedProvider{responses: []model.GeneratedResponse{
		{Content: `{"tool":"tester","parameters":{}}`},
		{Content: `{"tool":"sys_read_file","parameters":{"path":"main.go"}}`},
	}}

	resp := runScripted(t, b, p, "base")
	if got := resp.Metadata["auto_finished"]; got != true {
		t.Fatalf("auto_finished = %v", got)
	}
	if got := resp.Metadata["agent_turns"]; got != 2 {
		t.Fatalf("agent_turns = %v, want 2", got)
	}
	if readerCalls != 0 {
		t.Fatalf("read executed after passed verification: %d", readerCalls)
	}
	if !strings.Contains(resp.Content, "Tests passed") {
		t.Fatalf("content = %q", resp.Content)
	}
}

func TestExecuteParsedCallsDedupesBatch(t *testing.T) {
	calls := 0
	b := runtimeTestBrain(probeTool(func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
		calls++
		return &tooling.ToolResult{Content: "ok", Status: "success"}, nil
	}))
	outcomes, err := b.executeParsedCalls(context.Background(), []ParsedToolCall{
		{Tool: "probe", Args: json.RawMessage(`{"value":"same"}`)},
		{Tool: "probe", Args: json.RawMessage(`{"value":"same"}`)},
	}, prompt.IntentCRUD, true, b.agentLimits())
	if err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("execute calls = %d, want 1", calls)
	}
	if len(outcomes) != 2 || !strings.Contains(outcomes[1].Observation, "Skipped duplicate") || !outcomes[1].Skipped {
		t.Fatalf("outcomes = %+v", outcomes)
	}
}

func TestExecuteParsedCallsCapsUniqueBatch(t *testing.T) {
	calls := 0
	b := runtimeTestBrain(probeTool(func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
		calls++
		return &tooling.ToolResult{Content: "ok", Status: "success"}, nil
	}))
	parsed := make([]ParsedToolCall, 0, maxUniqueToolCallsPerResponse+5)
	for i := 0; i < maxUniqueToolCallsPerResponse+5; i++ {
		parsed = append(parsed, ParsedToolCall{
			Tool: "probe",
			Args: json.RawMessage(fmt.Sprintf(`{"value":"v%d"}`, i)),
		})
	}
	outcomes, err := b.executeParsedCalls(context.Background(), parsed, prompt.IntentCRUD, true, b.agentLimits())
	if err != nil {
		t.Fatal(err)
	}
	if calls != maxUniqueToolCallsPerResponse {
		t.Fatalf("execute calls = %d, want %d", calls, maxUniqueToolCallsPerResponse)
	}
	if len(outcomes) != len(parsed) {
		t.Fatalf("outcomes = %d, want %d", len(outcomes), len(parsed))
	}
	if !outcomes[len(outcomes)-1].CapSkipped || !outcomes[len(outcomes)-1].Skipped {
		t.Fatalf("last outcome = %+v", outcomes[len(outcomes)-1])
	}
}

func TestRunAgentDoesNotAutoFinishOnNoTests(t *testing.T) {
	tester := &fakeTool{
		meta: tooling.ToolMetadata{Name: "tester", Source: "system"},
		run: func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
			return &tooling.ToolResult{Content: "? example.com/x [no test files]", Status: "success"}, nil
		},
	}
	b := runtimeTestBrain(tester)
	p := &scriptedProvider{responses: []model.GeneratedResponse{
		{Content: `{"tool":"tester","parameters":{}}`},
		{Content: "Need to add a real test."},
	}}
	resp := runScripted(t, b, p, "base")
	if got := resp.Metadata["auto_finished"]; got != false {
		t.Fatalf("auto_finished = %v", got)
	}
	if resp.Content != "Need to add a real test." {
		t.Fatalf("content = %q", resp.Content)
	}
}
