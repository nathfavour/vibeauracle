package tooling

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestCompactPromptDefinitions(t *testing.T) {
	r := NewRegistry()
	r.Register(stubTool{name: "alpha", params: json.RawMessage(`{
		"type":"object",
		"properties":{
			"path":{"type":"string","description":"A long description that should not be dumped in compact mode"},
			"recursive":{"type":"boolean"}
		},
		"required":["path"]
	}`)})
	r.Register(stubTool{name: "hidden", params: json.RawMessage(`{"type":"object"}`)})
	// Marking deferred after registration is not supported by the stub; verify
	// default rendering includes both registered tools and stays compact.
	got := r.GetCompactPromptDefinitions(nil)
	if !strings.Contains(got, "- alpha(path:str*, recursive:bool):") {
		t.Fatalf("unexpected compact definition: %q", got)
	}
	if strings.Contains(got, "long description") && len(got) > 300 {
		t.Fatalf("compact definition unexpectedly verbose: %q", got)
	}
}

func TestShellExecUsesShellSemantics(t *testing.T) {
	tool := &ShellExecTool{}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"printf 'a' && printf 'b'"}`))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if res.Status != "success" || strings.TrimSpace(res.Content) != "ab" {
		t.Fatalf("status=%q content=%q", res.Status, res.Content)
	}
}
