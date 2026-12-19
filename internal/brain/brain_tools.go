package brain

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"hash/fnv"
	"math"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/nathfavour/vibeauracle/internal/doctor"
	"github.com/nathfavour/vibeauracle/prompt"
	"github.com/nathfavour/vibeauracle/tooling"
)

type executedToolCall struct {
	Tool         string
	ResolvedName string
	ArgsDigest   string
	Success      bool
	Observation  string
	Artifacts    []string
	Verifier     bool
	Mutating     bool
	Skipped      bool
	CapSkipped   bool
}

func (b *Brain) executeToolCalls(ctx context.Context, input string, intent prompt.Intent) (bool, string, error, error) {
	parsed := ParseToolCalls(input)
	if len(parsed.Calls) == 0 && len(parsed.Errors) == 0 {
		return false, "", nil, nil
	}
	limits := b.agentLimits()
	outcomes, interventionErr := b.executeParsedCalls(ctx, parsed.Calls, intent, true, limits)
	var parts []string
	var lastErr error
	for _, e := range parsed.Errors {
		parts = append(parts, "Error: "+e)
		lastErr = fmt.Errorf("%s", e)
	}
	for _, o := range outcomes {
		parts = append(parts, fmt.Sprintf("[%s]: %s", o.Tool, o.Observation))
		if !o.Success {
			lastErr = fmt.Errorf("%s: %s", o.Tool, o.Observation)
		}
	}
	return true, strings.Join(parts, "\n"), interventionErr, lastErr
}

// ExecuteTool allows direct, non-agentic execution of a registered tool.
func (b *Brain) ExecuteTool(ctx context.Context, name string, args json.RawMessage) (*tooling.ToolResult, error) {
	t, found := b.tools.Get(name)
	if !found {
		return nil, fmt.Errorf("tool '%s' not found", name)
	}
	return t.Execute(ctx, args)
}

const maxUniqueToolCallsPerResponse = 8

func (b *Brain) executeParsedCalls(ctx context.Context, calls []ParsedToolCall, intent prompt.Intent, silent bool, limits agentLimits) ([]executedToolCall, error) {
	outcomes := make([]executedToolCall, 0, len(calls))
	seenBatch := make(map[string]bool, len(calls))
	executedUnique := 0
	for _, call := range calls {
		outcome := executedToolCall{Tool: call.Tool, ArgsDigest: hashBytes(call.Args)}
		if call.ArgErr != "" {
			outcome.Observation = fmt.Sprintf("Error: invalid arguments for tool %q: %s. Pass arguments as a JSON object: {\"tool\":%q,\"parameters\":{...}}.", call.Tool, call.ArgErr, call.Tool)
			outcomes = append(outcomes, outcome)
			continue
		}

		// Security: block tool execution in chat/ask modes unless explicitly authorized.
		if intent == prompt.IntentChat || intent == prompt.IntentAsk {
			if !silent {
				tooling.ReportStatus("🛡️", "security", fmt.Sprintf("Blocked tool call '%s' in %s mode", call.Tool, intent))
			}
			outcome.Observation = fmt.Sprintf("Error: tool execution is disabled in %s mode. Answer in plain text, or use /do for actions.", intent)
			outcomes = append(outcomes, outcome)
			continue
		}

		tool, resolved, suggestions := b.resolveTool(call.Tool)
		if tool == nil {
			msg := fmt.Sprintf("Error: unknown tool %q.", call.Tool)
			if len(suggestions) > 0 {
				msg += " Did you mean: " + strings.Join(suggestions, ", ") + "?"
			}
			msg += " Use sys_tool_wand {\"action\":\"search\",\"query\":\"...\"} to discover tools."
			outcome.ResolvedName = call.Tool
			outcome.Observation = msg
			outcomes = append(outcomes, outcome)
			doctor.Send("brain", "error", "Tool not found", map[string]any{"tool": call.Tool})
			continue
		}
		outcome.ResolvedName = resolved

		prepared, err := b.prepareToolArgs(tool, call.Args)
		if err != nil {
			outcome.ArgsDigest = hashBytes(call.Args)
			outcome.Observation = fmt.Sprintf("Error: invalid arguments for %s: %v. Retry with corrected arguments: {\"tool\":%q,\"parameters\":{...}}.", resolved, err, resolved)
			outcomes = append(outcomes, outcome)
			continue
		}
		outcome.ArgsDigest = hashBytes(prepared)
		outcome.Verifier = isVerificationToolCall(resolved, prepared)
		outcome.Mutating = isMutatingToolCall(resolved, prepared)

		batchKey := resolved + "|" + string(prepared)
		if seenBatch[batchKey] {
			outcome.Success = true
			outcome.Skipped = true
			outcome.Observation = "Skipped duplicate call in this message; use the earlier result."
			outcomes = append(outcomes, outcome)
			continue
		}
		seenBatch[batchKey] = true
		if executedUnique >= maxUniqueToolCallsPerResponse {
			outcome.Skipped = true
			outcome.CapSkipped = true
			outcome.Observation = fmt.Sprintf("Skipped: at most %d unique tool calls per response; continue next turn.", maxUniqueToolCallsPerResponse)
			outcomes = append(outcomes, outcome)
			continue
		}
		executedUnique++

		if !silent {
			reportToolExecution(resolved, prepared)
		}

		toolTimeout := limits.ToolTimeout
		if toolTimeout <= 0 {
			toolTimeout = time.Duration(defaultToolTimeoutSeconds) * time.Second
		}
		toolCtx, cancel := context.WithTimeout(ctx, toolTimeout)
		res, execErr := tool.Execute(toolCtx, prepared)
		cancel()

		if execErr != nil {
			if strings.Contains(execErr.Error(), "intervention required") {
				doctor.Send("brain", "intervention", "Intervention required", map[string]any{"tool": resolved})
				return outcomes, execErr
			}
			outcome.Success = false
			if errors.Is(execErr, context.DeadlineExceeded) || errors.Is(toolCtx.Err(), context.DeadlineExceeded) {
				outcome.Observation = fmt.Sprintf("Error: tool %s timed out after %s", resolved, toolTimeout)
			} else {
				outcome.Observation = formatToolError(res, execErr)
			}
			outcomes = append(outcomes, outcome)
			doctor.Send("brain", "error", "Tool execution failed", map[string]any{"tool": resolved, "error": execErr.Error()})
			continue
		}

		obs, success := formatToolResult(res)
		outcome.Success = success
		outcome.Observation = obs
		if res != nil {
			outcome.Artifacts = append(outcome.Artifacts, res.Artifacts...)
		}
		if resolved == "sys_write_file" || resolved == "sys_patch" || resolved == "sys_edit" {
			if p := extractPathArg(prepared); p != "" {
				outcome.Artifacts = append(outcome.Artifacts, p)
			}
		}
		if !success {
			doctor.Send("brain", "error", "Tool reported failure", map[string]any{"tool": resolved, "observation": obs})
		}
		outcomes = append(outcomes, outcome)
	}
	return outcomes, nil
}

func reportToolExecution(name string, args json.RawMessage) {
	extra := ""
	switch name {
	case "sys_shell_exec":
		var in struct {
			Command string `json:"command"`
		}
		if json.Unmarshal(args, &in) == nil {
			extra = "cmd:" + in.Command
		}
	case "sys_write_file":
		var in struct {
			Path    string `json:"path"`
			Content string `json:"content"`
		}
		if json.Unmarshal(args, &in) == nil {
			extra = "file:" + in.Path + "\n" + in.Content
		}
	case "sys_patch":
		var in struct {
			Path  string `json:"path"`
			Patch string `json:"patch"`
		}
		if json.Unmarshal(args, &in) == nil {
			extra = "patch:" + in.Path + "\n" + in.Patch
		}
	case "sys_edit":
		var in struct {
			Path string `json:"path"`
			Old  string `json:"old"`
			New  string `json:"new"`
		}
		if json.Unmarshal(args, &in) == nil {
			extra = "edit:" + in.Path + "\n-" + in.Old + "\n+" + in.New
		}
	}
	if extra != "" {
		tooling.ReportStatus("🔧", "exec", fmt.Sprintf("Executing %s", name), extra)
	} else {
		tooling.ReportStatus("🔧", "tool", fmt.Sprintf("Executing: %s", name))
	}
}

func formatToolResult(res *tooling.ToolResult) (string, bool) {
	if res == nil {
		return "error: tool returned no result", false
	}
	success := res.Error == nil && res.Status != "error"
	content := strings.TrimSpace(res.Content)
	if content == "" {
		switch {
		case res.Error != nil:
			content = res.Error.Error()
		case res.Status != "":
			content = res.Status
		default:
			if success {
				content = "ok"
			} else {
				content = "failed"
			}
		}
	} else if res.Error != nil && !strings.Contains(content, res.Error.Error()) {
		content += "\n" + res.Error.Error()
	}
	if success {
		return content, true
	}
	return "error: " + content, false
}

func formatToolError(res *tooling.ToolResult, err error) string {
	msg := err.Error()
	if res != nil && strings.TrimSpace(res.Content) != "" && !strings.Contains(res.Content, msg) {
		msg = strings.TrimSpace(res.Content) + "\nError: " + msg
	}
	return "error: " + msg
}

func extractPathArg(args json.RawMessage) string {
	var in struct {
		Path string `json:"path"`
	}
	if json.Unmarshal(args, &in) == nil {
		return in.Path
	}
	return ""
}

func hashBytes(b []byte) string {
	h := fnv.New64a()
	_, _ = h.Write(b)
	return strconv.FormatUint(h.Sum64(), 16)
}

// ---- Tool name resolution ----

var toolAliases = map[string]string{
	"read":           "sys_read_file",
	"read_file":      "sys_read_file",
	"cat":            "sys_read_file",
	"open_file":      "sys_read_file",
	"write":          "sys_write_file",
	"write_file":     "sys_write_file",
	"create_file":    "sys_write_file",
	"save_file":      "sys_write_file",
	"patch":          "sys_patch",
	"apply_patch":    "sys_patch",
	"edit":           "sys_edit",
	"edit_file":      "sys_edit",
	"replace_file":   "sys_edit",
	"replace":        "sys_edit",
	"shell":          "sys_shell_exec",
	"shell_exec":     "sys_shell_exec",
	"exec":           "sys_shell_exec",
	"run":            "sys_shell_exec",
	"bash":           "sys_shell_exec",
	"sh":             "sys_shell_exec",
	"command":        "sys_shell_exec",
	"run_command":    "sys_shell_exec",
	"ls":             "fs_list_dir",
	"list_dir":       "fs_list_dir",
	"list_directory": "fs_list_dir",
	"dir":            "fs_list_dir",
	"grep":           "fs_grep",
	"search_files":   "fs_grep",
	"find":           "fs_grep",
	"ripgrep":        "fs_grep",
	"stat":           "fs_stat",
	"file_stat":      "fs_stat",
	"info":           "sys_info",
	"sysinfo":        "sys_info",
	"system_info":    "sys_info",
	"wand":           "sys_tool_wand",
	"tool_search":    "sys_tool_wand",
	"search_tools":   "sys_tool_wand",
	"find_tool":      "sys_tool_wand",
	"outline":        "lang_outline",
	"code_outline":   "lang_outline",
	"symbols":        "lang_outline",
	"index":          "lang_index",
	"code_index":     "lang_index",
	"check":          "lang_check",
	"lint":           "lang_check",
	"detect":         "lang_detect",
	"test":           "tester",
	"tests":          "tester",
	"run_tests":      "tester",
	"git_status":     "scm_status",
	"status":         "scm_status",
	"git_add":        "scm_add",
	"git_commit":     "scm_commit",
	"fetch":          "http_fetch",
	"fetch_url":      "http_fetch",
	"http_get":       "http_fetch",
	"search_web":     "web_search",
	"mcp_list":       "mcp_tools",
	"list_mcp_tools": "mcp_tools",
	"call_mcp":       "mcp_call",
}

func canonicalToolName(s string) string {
	s = strings.ToLower(strings.TrimSpace(strings.Trim(s, "`\"' ")))
	s = strings.NewReplacer("-", "_", ".", "_", "/", "_", " ", "_").Replace(s)
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	s = strings.Trim(s, "_")
	if strings.HasPrefix(s, "mcp_") {
		return s
	}
	for _, prefix := range []string{"functions_", "tools_"} {
		s = strings.TrimPrefix(s, prefix)
	}
	for _, prefix := range []string{"sys_", "fs_", "lang_", "scm_", "lsp_", "gh_"} {
		if strings.HasPrefix(s, prefix) && len(s) > len(prefix) {
			return strings.TrimPrefix(s, prefix)
		}
	}
	return s
}

func (b *Brain) resolveTool(name string) (tooling.Tool, string, []string) {
	cleaned := strings.TrimSpace(strings.Trim(name, "`\"' "))
	if t, ok := b.tools.Get(cleaned); ok {
		return t, t.Metadata().Name, nil
	}
	lower := strings.ToLower(cleaned)
	if t, ok := b.tools.Get(lower); ok {
		return t, t.Metadata().Name, nil
	}
	canon := canonicalToolName(cleaned)
	for _, key := range []string{lower, canon} {
		if target, ok := toolAliases[key]; ok {
			if t, ok := b.tools.Get(target); ok {
				return t, target, nil
			}
		}
	}

	all := b.tools.List()
	var matches []string
	for _, t := range all {
		m := t.Metadata().Name
		if strings.ToLower(m) == lower || canonicalToolName(m) == canon {
			matches = append(matches, m)
		}
	}
	if len(matches) == 1 {
		if t, ok := b.tools.Get(matches[0]); ok {
			return t, matches[0], nil
		}
	}
	if len(matches) > 1 {
		return nil, "", matches
	}
	return nil, "", suggestToolNames(cleaned, all, 3)
}

func suggestToolNames(input string, tools []tooling.Tool, limit int) []string {
	in := strings.ReplaceAll(canonicalToolName(input), "_", "")
	if in == "" {
		return nil
	}
	type candidate struct {
		name string
		dist int
	}
	var cands []candidate
	for _, t := range tools {
		name := t.Metadata().Name
		cn := strings.ReplaceAll(canonicalToolName(name), "_", "")
		d := levenshtein(in, cn)
		maxDist := len(in)/2 + 2
		if d <= maxDist || strings.Contains(cn, in) || strings.Contains(in, cn) {
			cands = append(cands, candidate{name: name, dist: d})
		}
	}
	sort.Slice(cands, func(i, j int) bool {
		if cands[i].dist == cands[j].dist {
			return cands[i].name < cands[j].name
		}
		return cands[i].dist < cands[j].dist
	})
	if len(cands) > limit {
		cands = cands[:limit]
	}
	out := make([]string, len(cands))
	for i, c := range cands {
		out[i] = c.name
	}
	return out
}

func levenshtein(a, b string) int {
	ra, rb := []rune(a), []rune(b)
	if len(ra) == 0 {
		return len(rb)
	}
	if len(rb) == 0 {
		return len(ra)
	}
	prev := make([]int, len(rb)+1)
	cur := make([]int, len(rb)+1)
	for j := 0; j <= len(rb); j++ {
		prev[j] = j
	}
	for i := 1; i <= len(ra); i++ {
		cur[0] = i
		for j := 1; j <= len(rb); j++ {
			cost := 1
			if ra[i-1] == rb[j-1] {
				cost = 0
			}
			cur[j] = min3(cur[j-1]+1, prev[j]+1, prev[j-1]+cost)
		}
		prev, cur = cur, prev
	}
	return prev[len(rb)]
}

func min3(a, b, c int) int {
	if a < b {
		if a < c {
			return a
		}
		return c
	}
	if b < c {
		return b
	}
	return c
}

// ---- Argument normalization and validation ----

var paramAliasTargets = map[string][]string{
	"path":      {"file", "filepath", "file_path", "filename", "file_name", "target", "target_file", "dir", "directory", "folder", "root"},
	"content":   {"contents", "text", "body", "code", "new_content"},
	"patch":     {"diff", "unified_diff", "changes"},
	"old":       {"old_string", "old_text", "find", "match_text"},
	"new":       {"new_string", "new_text", "replacement", "replace_with"},
	"all":       {"replace_all", "global"},
	"pattern":   {"regex", "regexp", "search", "query", "term", "needle", "match"},
	"command":   {"cmd", "script", "executable", "shell_command", "shell"},
	"action":    {"op", "operation"},
	"query":     {"q", "search", "term", "keywords"},
	"files":     {"file_list", "paths", "filepaths"},
	"recursive": {"recurse", "recursive_search"},
}

type toolParamSchema struct {
	Properties map[string]map[string]any
	Required   []string
}

func parseToolParamSchema(raw json.RawMessage) toolParamSchema {
	var s toolParamSchema
	if len(bytes.TrimSpace(raw)) == 0 {
		return s
	}
	if err := json.Unmarshal(raw, &s); err != nil {
		return toolParamSchema{}
	}
	return s
}

func (b *Brain) prepareToolArgs(tool tooling.Tool, raw json.RawMessage) (json.RawMessage, error) {
	var value any
	if len(bytes.TrimSpace(raw)) > 0 {
		if v, err := unmarshalJSONAny(string(raw)); err == nil {
			value = v
		} else if v, err2 := decodeJSONLoose(string(raw)); err2 == nil {
			value = v
		} else {
			return nil, fmt.Errorf("arguments are not valid JSON")
		}
	}
	if s, ok := value.(string); ok {
		trimmed := strings.TrimSpace(s)
		if trimmed == "" {
			value = map[string]any{}
		} else {
			parsed, err := decodeJSONLoose(trimmed)
			if err != nil {
				return nil, fmt.Errorf("arguments string is not valid JSON")
			}
			value = parsed
		}
	}
	if value == nil {
		value = map[string]any{}
	}
	args, ok := value.(map[string]any)
	if !ok {
		return nil, fmt.Errorf("arguments must be a JSON object, got %s", jsonKind(value))
	}

	schema := parseToolParamSchema(tool.Metadata().Parameters)
	if len(schema.Properties) > 0 {
		props := schema.Properties
		normProps := make(map[string]string, len(props))
		for prop := range props {
			normProps[canonicalParamName(prop)] = prop
		}
		aliasToProp := make(map[string]string)
		for target, aliases := range paramAliasTargets {
			if _, ok := props[target]; !ok {
				continue
			}
			for _, alias := range aliases {
				aliasToProp[canonicalParamName(alias)] = target
			}
		}

		normalized := make(map[string]any, len(args))
		for k, v := range args {
			target := k
			if _, ok := props[k]; !ok {
				if p, ok := normProps[canonicalParamName(k)]; ok {
					target = p
				} else if p, ok := aliasToProp[canonicalParamName(k)]; ok {
					target = p
				}
			}
			if _, exists := normalized[target]; !exists || target == k {
				normalized[target] = v
			}
		}

		for prop, propSchema := range props {
			v, exists := normalized[prop]
			if !exists {
				continue
			}
			coerced, err := coerceArgValue(v, propSchema)
			if err != nil {
				return nil, fmt.Errorf("parameter %q %v", prop, err)
			}
			normalized[prop] = coerced
		}

		var missing []string
		for _, req := range schema.Required {
			if _, ok := normalized[req]; !ok {
				missing = append(missing, req)
			}
		}
		if len(missing) > 0 {
			return nil, fmt.Errorf("missing required parameter(s): %s; expected: %s", strings.Join(missing, ", "), describeToolParams(schema))
		}
		args = normalized
	}

	out, err := json.Marshal(args)
	if err != nil {
		return nil, fmt.Errorf("encoding arguments: %w", err)
	}
	return out, nil
}

func canonicalParamName(s string) string {
	s = strings.ToLower(strings.TrimSpace(s))
	s = strings.NewReplacer("-", "_", " ", "_").Replace(s)
	for strings.Contains(s, "__") {
		s = strings.ReplaceAll(s, "__", "_")
	}
	return strings.Trim(s, "_")
}

func coerceArgValue(v any, schema map[string]any) (any, error) {
	typ := schemaType(schema["type"])
	var out any
	switch typ {
	case "string":
		switch x := v.(type) {
		case string:
			out = x
		case json.Number:
			out = x.String()
		case float64:
			out = strconv.FormatFloat(x, 'f', -1, 64)
		case int:
			out = strconv.Itoa(x)
		case int64:
			out = strconv.FormatInt(x, 10)
		case bool:
			out = strconv.FormatBool(x)
		case []any:
			parts := make([]string, 0, len(x))
			for _, item := range x {
				parts = append(parts, fmt.Sprint(item))
			}
			out = strings.Join(parts, "\n")
		default:
			return nil, fmt.Errorf("must be a string, got %s", jsonKind(v))
		}
	case "integer":
		switch x := v.(type) {
		case json.Number:
			if i, err := x.Int64(); err == nil {
				out = i
			} else if f, err := x.Float64(); err == nil && f == math.Trunc(f) {
				out = int64(f)
			} else {
				return nil, fmt.Errorf("must be an integer")
			}
		case float64:
			if x != math.Trunc(x) {
				return nil, fmt.Errorf("must be an integer")
			}
			out = int64(x)
		case int:
			out = int64(x)
		case int64:
			out = x
		case string:
			i, err := strconv.ParseInt(strings.TrimSpace(x), 10, 64)
			if err != nil {
				return nil, fmt.Errorf("must be an integer")
			}
			out = i
		default:
			return nil, fmt.Errorf("must be an integer, got %s", jsonKind(v))
		}
	case "number":
		switch x := v.(type) {
		case json.Number:
			f, err := x.Float64()
			if err != nil {
				return nil, fmt.Errorf("must be a number")
			}
			out = f
		case float64:
			out = x
		case int:
			out = float64(x)
		case int64:
			out = float64(x)
		case string:
			f, err := strconv.ParseFloat(strings.TrimSpace(x), 64)
			if err != nil {
				return nil, fmt.Errorf("must be a number")
			}
			out = f
		default:
			return nil, fmt.Errorf("must be a number, got %s", jsonKind(v))
		}
	case "boolean":
		switch x := v.(type) {
		case bool:
			out = x
		case string:
			switch strings.ToLower(strings.TrimSpace(x)) {
			case "true", "1", "yes", "y":
				out = true
			case "false", "0", "no", "n":
				out = false
			default:
				return nil, fmt.Errorf("must be a boolean")
			}
		case json.Number:
			if i, err := x.Int64(); err == nil && (i == 0 || i == 1) {
				out = i == 1
			} else {
				return nil, fmt.Errorf("must be a boolean")
			}
		case float64:
			if x == 0 || x == 1 {
				out = x == 1
			} else {
				return nil, fmt.Errorf("must be a boolean")
			}
		default:
			return nil, fmt.Errorf("must be a boolean, got %s", jsonKind(v))
		}
	case "array":
		switch x := v.(type) {
		case []any:
			out = x
		case string:
			trimmed := strings.TrimSpace(x)
			if trimmed == "" {
				out = []any{}
				break
			}
			if strings.HasPrefix(trimmed, "[") {
				parsed, err := decodeJSONLoose(trimmed)
				if err != nil {
					return nil, fmt.Errorf("must be an array")
				}
				arr, ok := parsed.([]any)
				if !ok {
					return nil, fmt.Errorf("must be an array")
				}
				out = arr
			} else {
				itemSchema, _ := schema["items"].(map[string]any)
				fields := strings.Fields(trimmed)
				if len(fields) > 1 && schemaType(itemSchema["type"]) == "string" {
					arr := make([]any, len(fields))
					for i, f := range fields {
						arr[i] = f
					}
					out = arr
				} else {
					out = []any{trimmed}
				}
			}
		default:
			return nil, fmt.Errorf("must be an array, got %s", jsonKind(v))
		}
	case "object":
		switch x := v.(type) {
		case map[string]any:
			out = x
		case string:
			parsed, err := decodeJSONLoose(strings.TrimSpace(x))
			if err != nil {
				return nil, fmt.Errorf("must be an object")
			}
			m, ok := parsed.(map[string]any)
			if !ok {
				return nil, fmt.Errorf("must be an object")
			}
			out = m
		default:
			return nil, fmt.Errorf("must be an object, got %s", jsonKind(v))
		}
	default:
		out = v
	}

	if enumRaw, ok := schema["enum"].([]any); ok && len(enumRaw) > 0 {
		allowed := false
		var allowedStrs []string
		for _, e := range enumRaw {
			s := fmt.Sprint(e)
			allowedStrs = append(allowedStrs, s)
			if fmt.Sprint(out) == s {
				allowed = true
			}
		}
		if !allowed {
			return nil, fmt.Errorf("must be one of: %s", strings.Join(allowedStrs, ", "))
		}
	}
	return out, nil
}

func schemaType(v any) string {
	switch t := v.(type) {
	case string:
		return t
	case []any:
		for _, item := range t {
			if s, ok := item.(string); ok && s != "null" {
				return s
			}
		}
	}
	return ""
}

func describeToolParams(schema toolParamSchema) string {
	required := make(map[string]bool, len(schema.Required))
	for _, r := range schema.Required {
		required[r] = true
	}
	names := make([]string, 0, len(schema.Properties))
	for name := range schema.Properties {
		names = append(names, name)
	}
	sort.Strings(names)
	parts := make([]string, 0, len(names))
	for _, name := range names {
		typ := schemaType(schema.Properties[name]["type"])
		if typ == "" {
			typ = "any"
		}
		marker := ""
		if required[name] {
			marker = "*"
		}
		parts = append(parts, name+":"+typ+marker)
	}
	return strings.Join(parts, ", ")
}
