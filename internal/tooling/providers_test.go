package tooling

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestSystemProviderIncludesNativeLanguageTools(t *testing.T) {
	p := NewSystemProvider(nil, nil, nil, nil)
	tools, err := p.Provide(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	names := map[string]bool{}
	for _, tool := range tools {
		names[tool.Metadata().Name] = true
	}
	for _, want := range []string{"lang_detect", "lang_outline", "lang_index", "lang_check", "fs_grep", "tester"} {
		if !names[want] {
			t.Errorf("missing tool %s", want)
		}
	}
}

type stubTool struct {
	name   string
	desc   string
	params json.RawMessage
}

func (s stubTool) Metadata() ToolMetadata {
	desc := s.desc
	if desc == "" {
		desc = "stub"
	}
	return ToolMetadata{Name: s.name, Description: desc, Parameters: s.params}
}
func (s stubTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	return &ToolResult{Status: "success"}, nil
}

func TestPromptDefinitionsCacheInvalidatesOnRegister(t *testing.T) {
	r := NewRegistry()
	r.Register(stubTool{name: "alpha", params: json.RawMessage(`{ "type" : "object" }`)})
	first := r.GetPromptDefinitions(nil)
	if !strings.Contains(first, "## Tool: alpha") {
		t.Fatalf("unexpected prompt: %q", first)
	}
	if strings.Contains(first, "\n") && !strings.Contains(first, `Parameters: {"type":"object"}`) {
		t.Fatalf("schema not compacted: %q", first)
	}
	r.Register(stubTool{name: "beta"})
	second := r.GetPromptDefinitions(nil)
	if !strings.Contains(second, "## Tool: beta") {
		t.Fatalf("cache was not invalidated: %q", second)
	}
}

func TestWandSurvivesProviderSync(t *testing.T) {
	r := Setup(nil, nil, nil)
	if _, ok := r.Get("sys_tool_wand"); !ok {
		t.Fatal("sys_tool_wand missing after setup")
	}
	r.RegisterProvider(NewSystemProvider(nil, nil, nil, nil))
	if err := r.Sync(context.Background()); err != nil {
		t.Fatal(err)
	}
	if _, ok := r.Get("sys_tool_wand"); !ok {
		t.Fatal("sys_tool_wand lost after sync")
	}
}
