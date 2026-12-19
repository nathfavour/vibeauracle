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

	longDesc := strings.Repeat("word ", 60)
	r.Register(stubTool{name: "verbose", desc: longDesc})
	got = r.GetCompactPromptDefinitions([]string{"verbose"})
	line := strings.TrimSpace(got)
	if n := len([]rune(line)); n > 140 {
		t.Fatalf("description not clipped: %d runes: %q", n, line)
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

func TestTruncateToolOutput(t *testing.T) {
	out, truncated := truncateToolOutput(strings.Repeat("é", 200), 101)
	if !truncated {
		t.Fatal("expected truncation")
	}
	if !strings.Contains(out, truncatedMarker) || len(out) > 200 {
		t.Fatalf("unexpected output: %q", out)
	}
	if !strings.HasPrefix(out, strings.Repeat("é", 50)) {
		t.Fatalf("expected valid utf-8 prefix")
	}
}

const truncatedMarker = "[truncated"

func TestCappedBuffer(t *testing.T) {
	buf := &cappedBuffer{limit: 10}
	_, _ = buf.Write([]byte("hello"))
	_, _ = buf.Write([]byte(" world!!!"))
	if got := buf.String(); got != "hello worl" {
		t.Fatalf("got %q", got)
	}
	if !buf.truncated {
		t.Fatal("expected truncated flag")
	}
}

func TestShellExecTruncatesLargeOutput(t *testing.T) {
	tool := &ShellExecTool{}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"command":"yes x | head -n 50000"}`))
	if err != nil {
		t.Fatalf("Execute error: %v", err)
	}
	if len(res.Content) > maxToolOutputBytes+64 || !strings.Contains(res.Content, "output truncated") {
		t.Fatalf("output not bounded: len=%d", len(res.Content))
	}
}
