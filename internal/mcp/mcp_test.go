package mcp

import (
	"context"
	"encoding/json"
	"os"
	"testing"
	"time"

	"github.com/nathfavour/vibeauracle/tooling"
)

type mockTool struct {
	name string
}

func (m *mockTool) Metadata() tooling.ToolMetadata {
	return tooling.ToolMetadata{Name: m.name}
}

func (m *mockTool) Execute(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
	return &tooling.ToolResult{Content: "mcp-result"}, nil
}

func TestBridge(t *testing.T) {
	reg := tooling.NewRegistry()
	reg.Register(&mockTool{name: "mcp-tool"})

	bridge := NewBridge(reg)

	tools := bridge.ListTools()
	if len(tools) != 1 || tools[0].Name != "mcp-tool" {
		t.Errorf("expected 1 tool 'mcp-tool', got %v", tools)
	}

	res, err := bridge.Execute(context.Background(), "mcp-tool", nil)
	if err != nil {
		t.Fatalf("Execute failed: %v", err)
	}

	tr, ok := res.(*tooling.ToolResult)
	if !ok || tr.Content != "mcp-result" {
		t.Errorf("unexpected result: %v", res)
	}
}

func TestStdioClientRoundTrip(t *testing.T) {
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	cfg := ServerConfig{
		Name:    "helper",
		Command: exe,
		Args:    []string{"-test.run=TestMCPHelperProcess"},
		Env:     EnvMap{"GO_WANT_MCP_HELPER": "1"},
	}
	client := NewClient(cfg)
	defer client.Close()

	ctx, cancel := context.WithTimeout(context.Background(), 10*time.Second)
	defer cancel()
	tools, err := client.ListTools(ctx)
	if err != nil {
		t.Fatalf("list tools: %v", err)
	}
	if len(tools) != 1 || tools[0].Name != "mcp-tool" {
		t.Fatalf("unexpected tools: %+v", tools)
	}
	res, err := client.CallTool(ctx, "mcp-tool", json.RawMessage(`{}`))
	if err != nil {
		t.Fatalf("call tool: %v", err)
	}
	if got := res.Text(); got != "mcp-result" {
		t.Fatalf("tool result = %q, want mcp-result", got)
	}
}

func TestMCPHelperProcess(t *testing.T) {
	if os.Getenv("GO_WANT_MCP_HELPER") != "1" {
		return
	}
	reg := tooling.NewRegistry()
	reg.Register(&mockTool{name: "mcp-tool"})
	if err := ServeStdio(context.Background(), reg, os.Stdin, os.Stdout); err != nil {
		os.Stderr.WriteString(err.Error())
		os.Exit(1)
	}
	os.Exit(0)
}
