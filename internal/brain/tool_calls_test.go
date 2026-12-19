package brain

import (
	"encoding/json"
	"strings"
	"testing"
)

func mustSingleCall(t *testing.T, input string) ParsedToolCall {
	t.Helper()
	res := ParseToolCalls(input)
	if len(res.Errors) > 0 {
		t.Fatalf("unexpected parse errors: %v", res.Errors)
	}
	if len(res.Calls) != 1 {
		t.Fatalf("expected 1 call, got %d: %+v", len(res.Calls), res.Calls)
	}
	return res.Calls[0]
}

func assertArgs(t *testing.T, call ParsedToolCall, wantKey, wantVal string) {
	t.Helper()
	var args map[string]any
	if err := json.Unmarshal(call.Args, &args); err != nil {
		t.Fatalf("invalid args %s: %v", call.Args, err)
	}
	if got, _ := args[wantKey].(string); got != wantVal {
		t.Fatalf("arg %q = %v, want %q (all args: %v)", wantKey, args[wantKey], wantVal, args)
	}
}

func TestParseToolCalls_Fenced(t *testing.T) {
	input := "Reading now.\n```json\n{\"tool\":\"sys_read_file\",\"parameters\":{\"path\":\"main.go\"}}\n```\n"
	call := mustSingleCall(t, input)
	if call.Tool != "sys_read_file" {
		t.Fatalf("tool = %q", call.Tool)
	}
	assertArgs(t, call, "path", "main.go")
	cleaned := CleanResponseWithParsed(input, ParseToolCalls(input))
	if cleaned != "Reading now." {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestParseToolCalls_BareFlatArgs(t *testing.T) {
	input := `{"tool":"sys_read_file","path":"internal/brain/brain.go"}`
	call := mustSingleCall(t, input)
	if call.Tool != "sys_read_file" {
		t.Fatalf("tool = %q", call.Tool)
	}
	assertArgs(t, call, "path", "internal/brain/brain.go")
}

func TestParseToolCalls_ArrayAndMultiple(t *testing.T) {
	input := "Plan:\n" + `[
		{"tool":"sys_read_file","parameters":{"path":"a.go"}},
		{"tool":"fs_grep","parameters":{"path":".","pattern":"TODO"}}
	]`
	res := ParseToolCalls(input)
	if len(res.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", res.Errors)
	}
	if len(res.Calls) != 2 {
		t.Fatalf("expected 2 calls, got %d", len(res.Calls))
	}
	if res.Calls[0].Tool != "sys_read_file" || res.Calls[1].Tool != "fs_grep" {
		t.Fatalf("unexpected calls: %+v", res.Calls)
	}
	if cleaned := CleanResponseWithParsed(input, res); cleaned != "Plan:" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestParseToolCalls_OpenAIAndWrappedShapes(t *testing.T) {
	cases := []string{
		`{"tool_calls":[{"id":"c1","type":"function","function":{"name":"sys_read_file","arguments":"{\"path\":\"x.go\"}"}}]}`,
		`{"tool_call":{"name":"sys_read_file","arguments":{"path":"x.go"}}}`,
		`<tool_call>{"name":"sys_read_file","arguments":{"path":"x.go"}}</tool_call>`,
	}
	for _, input := range cases {
		// The wrapper {"tool_call": ...} is treated as a normal JSON object; its
		// inner name+arguments shape is still recognized.
		res := ParseToolCalls(input)
		if len(res.Calls) == 0 {
			t.Fatalf("no calls parsed from %s", input)
		}
		call := res.Calls[0]
		if call.Tool != "sys_read_file" {
			t.Fatalf("tool = %q from %s", call.Tool, input)
		}
		assertArgs(t, call, "path", "x.go")
		cleaned := CleanResponseWithParsed(input, res)
		if cleaned != "" {
			t.Fatalf("expected empty clean response, got %q from %s", cleaned, input)
		}
	}
}

func TestParseToolCalls_RepairWeakJSON(t *testing.T) {
	inputs := []string{
		`{'tool': 'sys_write_file', 'parameters': {'path': 'a.txt', 'content': 'hi'}}`,
		`{tool: "sys_write_file", parameters: {path: "a.txt", content: "hi",},}`,
		`{"tool":"sys_write_file","parameters":{"path":"a.txt","content":"hi"},}`,
		`{"tool":"sys_write_file","parameters":{"path":"a.txt","content":"line1` + "\n" + `line2"}}`,
	}
	for _, input := range inputs {
		call := mustSingleCall(t, input)
		if call.Tool != "sys_write_file" {
			t.Fatalf("tool = %q from %q", call.Tool, input)
		}
		assertArgs(t, call, "path", "a.txt")
	}
}

func TestParseToolCalls_TruncatedJSON(t *testing.T) {
	input := `{"tool":"sys_read_file","parameters":{"path":"a.go"`
	call := mustSingleCall(t, input)
	if call.Tool != "sys_read_file" {
		t.Fatalf("tool = %q", call.Tool)
	}
	assertArgs(t, call, "path", "a.go")
}

func TestParseToolCalls_MalformedReportsErrorAndStrips(t *testing.T) {
	input := "Trying.\n```json\n{\"tool\": \"sys_read_file\", \"parameters\": \n```\n"
	res := ParseToolCalls(input)
	if len(res.Calls) != 0 {
		t.Fatalf("expected no calls, got %+v", res.Calls)
	}
	if len(res.Errors) == 0 {
		t.Fatal("expected a parse error")
	}
	cleaned := CleanResponseWithParsed(input, res)
	if strings.Contains(cleaned, "sys_read_file") || strings.TrimSpace(cleaned) != "Trying." {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestParseToolCalls_IgnoresThoughtBlocks(t *testing.T) {
	input := `<thought>maybe {"tool":"sys_read_file","parameters":{"path":"secret"}}</thought>` +
		`{"tool":"sys_info","parameters":{}}`
	res := ParseToolCalls(input)
	if len(res.Calls) != 1 || res.Calls[0].Tool != "sys_info" {
		t.Fatalf("calls = %+v", res.Calls)
	}
	if cleaned := CleanResponseWithParsed(input, res); cleaned != "" {
		t.Fatalf("cleaned = %q", cleaned)
	}
}

func TestParseToolCalls_NoFalsePositiveForGenericJSON(t *testing.T) {
	input := `Here is data: {"name":"widget","count":3}`
	res := ParseToolCalls(input)
	if len(res.Calls) != 0 || len(res.Errors) != 0 {
		t.Fatalf("unexpected parse result: %+v", res)
	}
	if cleaned := CleanResponseWithParsed(input, res); cleaned != input {
		t.Fatalf("generic JSON should be preserved, got %q", cleaned)
	}
}

func TestCleanResponseStripsSpecialTokens(t *testing.T) {
	raw := "Done. <|im_end|>\n<|start_header_id|>"
	if got := CleanResponse(raw); got != "Done." {
		t.Fatalf("cleaned = %q", got)
	}
}

func TestParseToolCalls_RepairsUnescapedQuotesAndNewlinesInContent(t *testing.T) {
	input := `{"tool":"sys_write_file","parameters":{"content":"package main

import "testing"

func TestAdd(t *testing.T) {
	result := Add(2, 3)
	if result != 5 {
		t.Errorf("Add(2, 3) = %d; want 5", result)
	}
}","path":"main_test.go"}}`
	call := mustSingleCall(t, input)
	if call.Tool != "sys_write_file" {
		t.Fatalf("tool = %q", call.Tool)
	}
	var args map[string]any
	if err := json.Unmarshal(call.Args, &args); err != nil {
		t.Fatalf("invalid args %s: %v", call.Args, err)
	}
	content, _ := args["content"].(string)
	if !strings.Contains(content, `import "testing"`) || !strings.Contains(content, `t.Errorf("Add(2, 3) = %d; want 5", result)`) {
		t.Fatalf("content = %q", content)
	}
	if args["path"] != "main_test.go" {
		t.Fatalf("path = %v", args["path"])
	}
}

func TestParseToolCalls_BareNamedFunctionSyntax(t *testing.T) {
	raw := `sys_edit{"path": "main.go", "old": "a - b", "new": "a + b"}`
	parsed := ParseToolCalls(raw)
	if len(parsed.Errors) != 0 {
		t.Fatalf("unexpected errors: %v", parsed.Errors)
	}
	if len(parsed.Calls) != 1 {
		t.Fatalf("calls = %+v", parsed.Calls)
	}
	if parsed.Calls[0].Tool != "sys_edit" {
		t.Fatalf("tool = %q", parsed.Calls[0].Tool)
	}
	if got := CleanResponseWithParsed(raw, parsed); got != "" {
		t.Fatalf("cleaned = %q", got)
	}
}
