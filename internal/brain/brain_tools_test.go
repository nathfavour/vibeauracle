package brain

import (
	"context"
	"encoding/json"
	"strings"
	"testing"

	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/tooling"
)

func TestResolveToolAliasesAndSuggestions(t *testing.T) {
	b := runtimeTestBrain(
		&fakeTool{meta: tooling.ToolMetadata{Name: "sys_read_file", Source: "system"}},
		&fakeTool{meta: tooling.ToolMetadata{Name: "sys_shell_exec", Source: "system"}},
	)
	cases := map[string]string{
		"read_file":      "sys_read_file",
		"SYS-READ-FILE":  "sys_read_file",
		"cat":            "sys_read_file",
		"bash":           "sys_shell_exec",
		"sys_shell_exec": "sys_shell_exec",
	}
	for input, want := range cases {
		tool, resolved, suggestions := b.resolveTool(input)
		if tool == nil {
			t.Fatalf("resolveTool(%q) failed, suggestions=%v", input, suggestions)
		}
		if resolved != want {
			t.Fatalf("resolveTool(%q) = %q, want %q", input, resolved, want)
		}
	}

	tool, _, suggestions := b.resolveTool("read_fil")
	if tool != nil {
		t.Fatalf("expected unknown tool")
	}
	found := false
	for _, s := range suggestions {
		if s == "sys_read_file" {
			found = true
		}
	}
	if !found {
		t.Fatalf("suggestions = %v, want sys_read_file", suggestions)
	}
}

func TestPrepareToolArgsNormalizesAndValidates(t *testing.T) {
	tool := &fakeTool{meta: tooling.ToolMetadata{
		Name:   "fs_list_dir",
		Source: "system",
		Parameters: json.RawMessage(`{
			"type":"object",
			"properties":{
				"path":{"type":"string"},
				"recursive":{"type":"boolean"},
				"limit":{"type":"integer"},
				"mode":{"type":"string","enum":["a","b"]}
			},
			"required":["path"]
		}`),
	}}
	b := runtimeTestBrain(tool)

	prepared, err := b.prepareToolArgs(tool, json.RawMessage(`{"file":"src","recurse":"yes","limit":"5","mode":"a"}`))
	if err != nil {
		t.Fatalf("prepareToolArgs error: %v", err)
	}
	if string(prepared) != `{"limit":5,"mode":"a","path":"src","recursive":true}` {
		t.Fatalf("prepared = %s", prepared)
	}

	if _, err := b.prepareToolArgs(tool, json.RawMessage(`{"limit":1}`)); err == nil || !strings.Contains(err.Error(), "missing required parameter(s): path") {
		t.Fatalf("expected missing path error, got %v", err)
	}
	if _, err := b.prepareToolArgs(tool, json.RawMessage(`{"path":"src","limit":"nope"}`)); err == nil || !strings.Contains(err.Error(), "must be an integer") {
		t.Fatalf("expected integer error, got %v", err)
	}
	if _, err := b.prepareToolArgs(tool, json.RawMessage(`{"path":"src","mode":"z"}`)); err == nil || !strings.Contains(err.Error(), "must be one of") {
		t.Fatalf("expected enum error, got %v", err)
	}
}

func TestExecuteParsedCallsAliasAndArtifacts(t *testing.T) {
	var got struct {
		Path    string `json:"path"`
		Content string `json:"content"`
	}
	tool := &fakeTool{
		meta: tooling.ToolMetadata{
			Name:       "sys_write_file",
			Source:     "system",
			Parameters: json.RawMessage(`{"type":"object","properties":{"path":{"type":"string"},"content":{"type":"string"}},"required":["path","content"]}`),
		},
		run: func(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
			_ = json.Unmarshal(args, &got)
			return &tooling.ToolResult{Content: "written", Status: "success"}, nil
		},
	}
	b := runtimeTestBrain(tool)
	outcomes, err := b.executeParsedCalls(context.Background(), []ParsedToolCall{{
		Tool: "write_file",
		Args: json.RawMessage(`{"file":"out.txt","contents":"hello"}`),
	}}, prompt.IntentCRUD, true, b.agentLimits())
	if err != nil {
		t.Fatalf("executeParsedCalls error: %v", err)
	}
	if len(outcomes) != 1 || !outcomes[0].Success {
		t.Fatalf("unexpected outcomes: %+v", outcomes)
	}
	if outcomes[0].ResolvedName != "sys_write_file" {
		t.Fatalf("resolved = %q", outcomes[0].ResolvedName)
	}
	if got.Path != "out.txt" || got.Content != "hello" {
		t.Fatalf("tool args = %+v", got)
	}
	if len(outcomes[0].Artifacts) != 1 || outcomes[0].Artifacts[0] != "out.txt" {
		t.Fatalf("artifacts = %v", outcomes[0].Artifacts)
	}
}

func TestExecuteParsedCallsBlocksChatIntent(t *testing.T) {
	b := runtimeTestBrain(probeTool(nil))
	outcomes, err := b.executeParsedCalls(context.Background(), []ParsedToolCall{{
		Tool: "probe",
		Args: json.RawMessage(`{"value":"x"}`),
	}}, prompt.IntentChat, true, b.agentLimits())
	if err != nil {
		t.Fatalf("executeParsedCalls error: %v", err)
	}
	if len(outcomes) != 1 || outcomes[0].Success || !strings.Contains(outcomes[0].Observation, "disabled in chat mode") {
		t.Fatalf("unexpected outcomes: %+v", outcomes)
	}
}
