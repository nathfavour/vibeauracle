package brain

import (
	"encoding/json"
	"fmt"
	"io"
	"regexp"
	"sort"
	"strings"
)

// ParsedToolCall is a single tool invocation extracted from a model response.
type ParsedToolCall struct {
	Tool   string
	Args   json.RawMessage
	ArgErr string
	Start  int
	End    int
}

type textSpan struct {
	start int
	end   int
}

type toolParseResult struct {
	Calls  []ParsedToolCall
	Errors []string
	spans  []textSpan
}

var (
	reReasoningBlock = regexp.MustCompile(`(?is)<(thought|thinking|reasoning)>.*?</(thought|thinking|reasoning)>`)
	reThoughtOpen    = regexp.MustCompile(`(?is)<thought>.*?</thought>|<thinking>.*?</thinking>|<reasoning>.*?</reasoning>`)
	reEmptyToolTag   = regexp.MustCompile(`(?is)</?(tool_call|tool-call|function_call)>\s*`)
	reEmptyFence     = regexp.MustCompile("(?s)[ \\t]*```[a-zA-Z0-9_-]*[ \\t]*\\r?\\n[ \\t]*```[ \\t]*")
	reSpecialTokens  = regexp.MustCompile(`<\|(?:im_start|im_end|endoftext|eot_id|start_header_id|end_header_id|end)\|>|</s>`)
	reBareNamedCall  = regexp.MustCompile(`\b((?:sys|fs|lang|shell|scm|mcp|vibe)_[a-z0-9_]+|tester)\s*(\(?)\s*\{`)
)

// ParseToolCalls extracts tool calls from model output in several common shapes:
// fenced or bare JSON objects/arrays, {"tool_calls": [...]}, OpenAI-style
// {"function": {"name": ..., "arguments": ...}}, and <tool_call> tags.
// It is intentionally tolerant of weak-model JSON mistakes.
func ParseToolCalls(input string) toolParseResult {
	masked := maskReasoningBlocks(input)

	fenceResult, covered := parseFencedToolCalls(masked)
	bareResult := parseBareToolCalls(masked, covered)
	namedResult := parseBareNamedToolCalls(masked, append(append([]textSpan{}, fenceResult.spans...), bareResult.spans...))

	var out toolParseResult
	out.Calls = append(out.Calls, fenceResult.Calls...)
	out.Calls = append(out.Calls, bareResult.Calls...)
	out.Calls = append(out.Calls, namedResult.Calls...)
	out.Errors = append(out.Errors, fenceResult.Errors...)
	out.Errors = append(out.Errors, bareResult.Errors...)
	out.Errors = append(out.Errors, namedResult.Errors...)
	out.spans = append(out.spans, fenceResult.spans...)
	out.spans = append(out.spans, bareResult.spans...)
	out.spans = append(out.spans, namedResult.spans...)
	return out
}

// parseBareNamedToolCalls handles weak-model function syntax like
// sys_edit{"path":"a.go","old":"x","new":"y"} or sys_read_file({"path":"a.go"}).
func parseBareNamedToolCalls(s string, covered []textSpan) toolParseResult {
	var res toolParseResult
	overlaps := func(start, end int) bool {
		for _, c := range covered {
			if start < c.end && end > c.start {
				return true
			}
		}
		return false
	}
	matches := reBareNamedCall.FindAllStringSubmatchIndex(s, -1)
	for _, m := range matches {
		start := m[0]
		name := s[m[2]:m[3]]
		hasParen := m[4] < m[5]
		brace := m[1] - 1
		end, ok := findJSONValueEnd(s, brace)
		if !ok {
			continue
		}
		if hasParen {
			j := end
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && s[j] == ')' {
				end = j + 1
			}
		}
		if overlaps(start, end) {
			continue
		}
		val, err := decodeJSONLoose(s[brace:end])
		if err != nil {
			continue
		}
		args, ok := val.(map[string]any)
		if !ok {
			continue
		}
		calls, errs := buildToolCall(name, args)
		if len(calls) == 0 && len(errs) == 0 {
			continue
		}
		span := textSpan{start: start, end: end}
		for i := range calls {
			calls[i].Start = span.start
			calls[i].End = span.end
		}
		res.Calls = append(res.Calls, calls...)
		res.Errors = append(res.Errors, errs...)
		if len(calls) > 0 {
			res.spans = append(res.spans, span)
		}
	}
	return res
}

func maskReasoningBlocks(s string) string {
	return reReasoningBlock.ReplaceAllStringFunc(s, func(m string) string {
		return strings.Repeat(" ", len(m))
	})
}

func parseFencedToolCalls(s string) (toolParseResult, []textSpan) {
	var res toolParseResult
	var covered []textSpan

	pos := 0
	for pos < len(s) {
		lineEnd := strings.IndexByte(s[pos:], '\n')
		if lineEnd == -1 {
			lineEnd = len(s)
		} else {
			lineEnd += pos
		}
		line := strings.TrimSpace(strings.TrimSuffix(s[pos:lineEnd], "\r"))
		if !strings.HasPrefix(line, "```") && !strings.HasPrefix(line, "~~~") {
			if lineEnd >= len(s) {
				break
			}
			pos = lineEnd + 1
			continue
		}

		marker := line[:3]
		info := strings.TrimSpace(line[3:])
		lang := ""
		if fields := strings.Fields(info); len(fields) > 0 {
			lang = strings.ToLower(fields[0])
		}

		contentStart := lineEnd + 1
		if contentStart > len(s) {
			contentStart = len(s)
		}
		closeStart := len(s)
		blockEnd := len(s)
		search := contentStart
		for search < len(s) {
			e := strings.IndexByte(s[search:], '\n')
			if e == -1 {
				e = len(s)
			} else {
				e += search
			}
			candidate := strings.TrimSpace(strings.TrimSuffix(s[search:e], "\r"))
			if strings.HasPrefix(candidate, marker) {
				closeStart = search
				if e < len(s) {
					blockEnd = e + 1
				} else {
					blockEnd = len(s)
				}
				break
			}
			if e >= len(s) {
				break
			}
			search = e + 1
		}

		content := s[contentStart:closeStart]
		trimmed := strings.TrimSpace(content)
		jsonishLang := lang == "" || lang == "json" || lang == "jsonc" || lang == "tool" || lang == "tool_call" || lang == "tool-call"
		looksJSON := strings.HasPrefix(trimmed, "{") || strings.HasPrefix(trimmed, "[")

		if jsonishLang && (looksJSON || looksToolLike(trimmed)) {
			// A JSON-ish fence will not be scanned again by the bare scanner.
			covered = append(covered, textSpan{start: pos, end: blockEnd})
			if trimmed != "" {
				if val, err := decodeJSONLoose(trimmed); err == nil {
					calls, errs := extractToolCallsFromValue(val)
					if len(calls) > 0 || len(errs) > 0 {
						span := textSpan{start: pos, end: blockEnd}
						for i := range calls {
							calls[i].Start = span.start
							calls[i].End = span.end
						}
						res.Calls = append(res.Calls, calls...)
						res.Errors = append(res.Errors, errs...)
						res.spans = append(res.spans, span)
					}
				} else if looksToolLike(trimmed) {
					res.Errors = append(res.Errors, fmt.Sprintf("malformed tool call JSON: %s", toolJSONExcerpt(trimmed)))
					span := textSpan{start: pos, end: blockEnd}
					res.spans = append(res.spans, span)
				}
			}
		}

		pos = blockEnd
		if pos <= lineEnd {
			pos = lineEnd + 1
		}
	}
	return res, covered
}

func parseBareToolCalls(s string, covered []textSpan) toolParseResult {
	var res toolParseResult
	isCovered := func(pos int) bool {
		for _, c := range covered {
			if pos >= c.start && pos < c.end {
				return true
			}
		}
		return false
	}

	for i := 0; i < len(s); {
		if isCovered(i) {
			i++
			continue
		}
		if s[i] != '{' && s[i] != '[' {
			i++
			continue
		}
		if end, ok := findJSONValueEnd(s, i); ok {
			candidate := s[i:end]
			if val, err := decodeJSONLoose(candidate); err == nil {
				calls, errs := extractToolCallsFromValue(val)
				if len(calls) > 0 || len(errs) > 0 {
					span := textSpan{start: i, end: end}
					for j := range calls {
						calls[j].Start = span.start
						calls[j].End = span.end
					}
					res.Calls = append(res.Calls, calls...)
					res.Errors = append(res.Errors, errs...)
					res.spans = append(res.spans, span)
				}
				i = end
				continue
			}
			if looksToolLike(candidate) {
				res.Errors = append(res.Errors, fmt.Sprintf("malformed tool call JSON: %s", toolJSONExcerpt(candidate)))
				res.spans = append(res.spans, textSpan{start: i, end: end})
			}
			i = end
			continue
		}

		// Unbalanced candidate: try to repair a truncated call from this point.
		rest := s[i:]
		if looksToolLike(rest) {
			if val, err := decodeJSONLoose(rest); err == nil {
				calls, errs := extractToolCallsFromValue(val)
				if len(calls) > 0 || len(errs) > 0 {
					span := textSpan{start: i, end: len(s)}
					for j := range calls {
						calls[j].Start = span.start
						calls[j].End = span.end
					}
					res.Calls = append(res.Calls, calls...)
					res.Errors = append(res.Errors, errs...)
					res.spans = append(res.spans, span)
					break
				}
			}
			res.Errors = append(res.Errors, fmt.Sprintf("malformed or truncated tool call JSON: %s", toolJSONExcerpt(rest)))
			res.spans = append(res.spans, textSpan{start: i, end: len(s)})
			break
		}
		i++
	}
	return res
}

func findJSONValueEnd(s string, start int) (int, bool) {
	if start >= len(s) || (s[start] != '{' && s[start] != '[') {
		return 0, false
	}
	stack := make([]byte, 0, 8)
	inString := false
	escaped := false
	for i := start; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
				continue
			}
			if c == '\\' {
				escaped = true
				continue
			}
			if c == '"' && looksLikeJSONStringEnd(s, i) {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) == 0 || stack[len(stack)-1] != c {
				return 0, false
			}
			stack = stack[:len(stack)-1]
			if len(stack) == 0 {
				return i + 1, true
			}
		}
	}
	return 0, false
}

func decodeJSONLoose(raw string) (any, error) {
	trimmed := strings.TrimSpace(raw)
	if trimmed == "" {
		return nil, fmt.Errorf("empty JSON")
	}
	if v, err := unmarshalJSONAny(trimmed); err == nil {
		return v, nil
	}
	repaired := repairJSON(trimmed)
	if v, err := unmarshalJSONAny(repaired); err == nil {
		return v, nil
	}
	return nil, fmt.Errorf("invalid JSON")
}

func unmarshalJSONAny(s string) (any, error) {
	dec := json.NewDecoder(strings.NewReader(s))
	dec.UseNumber()
	var v any
	if err := dec.Decode(&v); err != nil {
		return nil, err
	}
	var extra any
	if err := dec.Decode(&extra); err != io.EOF {
		if err == nil {
			return nil, fmt.Errorf("trailing data")
		}
		return nil, err
	}
	return v, nil
}

// looksLikeJSONStringEnd distinguishes a real closing quote from an
// unescaped quote inside a string (common in weak-model file content).
func looksLikeJSONStringEnd(s string, quotePos int) bool {
	j := quotePos + 1
	for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
		j++
	}
	if j >= len(s) {
		return true
	}
	switch s[j] {
	case '}', ']', ':':
		return true
	case ',':
		j++
		for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
			j++
		}
		if j >= len(s) {
			return true
		}
		c := s[j]
		if c == '"' || c == '}' || c == ']' || c == '-' || (c >= '0' && c <= '9') {
			return true
		}
		rest := s[j:]
		if strings.HasPrefix(rest, "true") || strings.HasPrefix(rest, "false") || strings.HasPrefix(rest, "null") {
			return true
		}
		if isIdentStart(c) {
			k := j + 1
			for k < len(s) && isIdentPart(s[k]) {
				k++
			}
			for k < len(s) && (s[k] == ' ' || s[k] == '\t' || s[k] == '\r' || s[k] == '\n') {
				k++
			}
			return k < len(s) && s[k] == ':'
		}
		return false
	}
	return false
}

func repairJSON(src string) string {
	var b strings.Builder
	b.Grow(len(src) + 16)
	inDouble := false
	inSingle := false

	for i := 0; i < len(src); {
		c := src[i]
		if inDouble {
			switch c {
			case '\\':
				if i+1 < len(src) {
					b.WriteByte(c)
					b.WriteByte(src[i+1])
					i += 2
				} else {
					b.WriteByte(c)
					i++
				}
			case '"':
				if looksLikeJSONStringEnd(src, i) {
					b.WriteByte(c)
					inDouble = false
				} else {
					b.WriteString(`\"`)
				}
				i++
			case '\n':
				b.WriteString(`\n`)
				i++
			case '\r':
				b.WriteString(`\r`)
				i++
			case '\t':
				b.WriteString(`\t`)
				i++
			default:
				b.WriteByte(c)
				i++
			}
			continue
		}
		if inSingle {
			switch c {
			case '\\':
				if i+1 < len(src) {
					n := src[i+1]
					switch n {
					case '\'':
						b.WriteByte('\'')
					case '"':
						b.WriteString(`\"`)
					case '\\':
						b.WriteString(`\\`)
					default:
						b.WriteByte('\\')
						b.WriteByte(n)
					}
					i += 2
				} else {
					b.WriteByte('\\')
					i++
				}
			case '\'':
				b.WriteByte('"')
				inSingle = false
				i++
			case '"':
				b.WriteString(`\"`)
				i++
			case '\n':
				b.WriteString(`\n`)
				i++
			case '\r':
				b.WriteString(`\r`)
				i++
			case '\t':
				b.WriteString(`\t`)
				i++
			default:
				b.WriteByte(c)
				i++
			}
			continue
		}

		if c == '/' && i+1 < len(src) && src[i+1] == '/' {
			i += 2
			for i < len(src) && src[i] != '\n' {
				i++
			}
			continue
		}
		if c == '/' && i+1 < len(src) && src[i+1] == '*' {
			i += 2
			for i+1 < len(src) && !(src[i] == '*' && src[i+1] == '/') {
				i++
			}
			if i+1 < len(src) {
				i += 2
			} else {
				i = len(src)
			}
			continue
		}
		switch c {
		case '"':
			inDouble = true
			b.WriteByte(c)
			i++
			continue
		case '\'':
			inSingle = true
			b.WriteByte('"')
			i++
			continue
		}
		if c == '{' || c == '}' || c == '[' || c == ']' || c == ',' || c == ':' ||
			c == ' ' || c == '\n' || c == '\r' || c == '\t' ||
			c == '-' || c == '+' || c == '.' || (c >= '0' && c <= '9') {
			b.WriteByte(c)
			i++
			continue
		}
		if isIdentStart(c) {
			start := i
			i++
			for i < len(src) && isIdentPart(src[i]) {
				i++
			}
			tok := src[start:i]
			j := i
			for j < len(src) && (src[j] == ' ' || src[j] == '\t' || src[j] == '\r' || src[j] == '\n') {
				j++
			}
			if j < len(src) && src[j] == ':' {
				b.WriteByte('"')
				b.WriteString(tok)
				b.WriteByte('"')
				continue
			}
			switch tok {
			case "True":
				b.WriteString("true")
			case "False":
				b.WriteString("false")
			case "None":
				b.WriteString("null")
			default:
				b.WriteString(tok)
			}
			continue
		}
		b.WriteByte(c)
		i++
	}
	if inSingle {
		b.WriteByte('"')
	}
	if inDouble {
		b.WriteByte('"')
	}

	out := stripTrailingCommas(b.String())
	return balanceJSONBrackets(out)
}

func isIdentStart(c byte) bool {
	return (c >= 'a' && c <= 'z') || (c >= 'A' && c <= 'Z') || c == '_'
}

func isIdentPart(c byte) bool {
	return isIdentStart(c) || (c >= '0' && c <= '9')
}

func stripTrailingCommas(s string) string {
	var b strings.Builder
	b.Grow(len(s))
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			b.WriteByte(c)
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		if c == '"' {
			inString = true
			b.WriteByte(c)
			continue
		}
		if c == ',' {
			j := i + 1
			for j < len(s) && (s[j] == ' ' || s[j] == '\t' || s[j] == '\r' || s[j] == '\n') {
				j++
			}
			if j < len(s) && (s[j] == '}' || s[j] == ']') {
				continue
			}
		}
		b.WriteByte(c)
	}
	return b.String()
}

func balanceJSONBrackets(s string) string {
	stack := make([]byte, 0, 8)
	inString := false
	escaped := false
	for i := 0; i < len(s); i++ {
		c := s[i]
		if inString {
			if escaped {
				escaped = false
			} else if c == '\\' {
				escaped = true
			} else if c == '"' {
				inString = false
			}
			continue
		}
		switch c {
		case '"':
			inString = true
		case '{':
			stack = append(stack, '}')
		case '[':
			stack = append(stack, ']')
		case '}', ']':
			if len(stack) > 0 && stack[len(stack)-1] == c {
				stack = stack[:len(stack)-1]
			}
		}
	}
	if len(stack) == 0 {
		return s
	}
	var b strings.Builder
	b.WriteString(s)
	for i := len(stack) - 1; i >= 0; i-- {
		b.WriteByte(stack[i])
	}
	return b.String()
}

func looksToolLike(s string) bool {
	if len(s) > 4000 {
		s = s[:4000]
	}
	lower := strings.ToLower(s)
	has := func(needle string) bool { return strings.Contains(lower, needle) }
	if has(`"tool"`) || has(`'tool'`) || has("tool_calls") || has("tool_call") ||
		has(`"function"`) || has(`'function'`) || has("function:") {
		return true
	}
	if has("tool:") || has("name:") {
		return true
	}
	if (has(`"name"`) || has(`'name'`) || has("name:")) &&
		(has(`"arguments"`) || has(`'arguments'`) || has(`"args"`) || has(`'args'`) ||
			has(`"parameters"`) || has(`'parameters'`) || has(`"input"`) || has(`'input'`) ||
			has("arguments:") || has("args:") || has("parameters:")) {
		return true
	}
	return false
}

func toolJSONExcerpt(s string) string {
	s = strings.TrimSpace(s)
	if len(s) > 160 {
		return s[:160] + "..."
	}
	return s
}

func extractToolCallsFromValue(v any) ([]ParsedToolCall, []string) {
	return extractToolCallsDepth(v, 0)
}

func extractToolCallsDepth(v any, depth int) ([]ParsedToolCall, []string) {
	if depth > 4 {
		return nil, nil
	}
	switch x := v.(type) {
	case []any:
		var calls []ParsedToolCall
		var errs []string
		for _, item := range x {
			cs, es := extractToolCallsDepth(item, depth+1)
			if len(cs) == 0 && len(es) == 0 {
				continue
			}
			calls = append(calls, cs...)
			errs = append(errs, es...)
		}
		return calls, errs

	case map[string]any:
		for _, key := range []string{"tool_calls", "toolCalls", "calls"} {
			if raw, ok := x[key]; ok {
				arr, ok := raw.([]any)
				if !ok {
					return nil, []string{fmt.Sprintf("%s must be an array", key)}
				}
				var calls []ParsedToolCall
				var errs []string
				for _, item := range arr {
					cs, es := extractToolCallsDepth(item, depth+1)
					calls = append(calls, cs...)
					errs = append(errs, es...)
				}
				if len(calls) > 0 || len(errs) > 0 {
					return calls, errs
				}
			}
		}
		if raw, ok := x["tool_call"]; ok {
			switch tv := raw.(type) {
			case map[string]any:
				return extractToolCallsDepth(tv, depth+1)
			case []any:
				var calls []ParsedToolCall
				var errs []string
				for _, item := range tv {
					cs, es := extractToolCallsDepth(item, depth+1)
					calls = append(calls, cs...)
					errs = append(errs, es...)
				}
				return calls, errs
			default:
				return nil, []string{"tool_call must be an object or array"}
			}
		}

		if fnRaw, ok := x["function"]; ok {
			if fn, ok := fnRaw.(map[string]any); ok {
				name, _ := fn["name"].(string)
				if name == "" {
					name, _ = fn["tool"].(string)
				}
				if strings.TrimSpace(name) == "" {
					return nil, []string{"tool call function is missing a name"}
				}
				if args, ok := pickArgsValue(fn); ok {
					return buildToolCall(name, args)
				}
				if args, ok := pickArgsValue(x); ok {
					return buildToolCall(name, args)
				}
				flat := map[string]any{}
				for k, val := range fn {
					if k == "name" || k == "tool" {
						continue
					}
					flat[k] = val
				}
				return buildToolCall(name, flat)
			}
		}

		if toolRaw, ok := x["tool"]; ok {
			var name string
			switch tv := toolRaw.(type) {
			case string:
				name = tv
			case map[string]any:
				name, _ = tv["name"].(string)
				if name == "" {
					name, _ = tv["tool"].(string)
				}
				if args, ok := pickArgsValue(tv); ok {
					return buildToolCall(name, args)
				}
			default:
				return nil, []string{"tool field must be a string or object"}
			}
			name = strings.TrimSpace(name)
			if name == "" {
				return nil, []string{"tool call is missing a tool name"}
			}
			if args, ok := pickToolWrapperArgs(x); ok {
				return buildToolCallWithExtras(name, args, x)
			}
			flat := map[string]any{}
			for k, val := range x {
				if k == "tool" {
					continue
				}
				flat[k] = val
			}
			return buildToolCall(name, flat)
		}

		if nameRaw, ok := x["name"]; ok {
			if name, ok := nameRaw.(string); ok && strings.TrimSpace(name) != "" {
				if args, has := pickArgsValue(x); has {
					return buildToolCallWithExtras(name, args, x)
				}
				if isCallEnvelopeOnly(x) {
					flat := map[string]any{}
					for k, val := range x {
						switch k {
						case "name", "type", "id":
							continue
						}
						flat[k] = val
					}
					return buildToolCall(name, flat)
				}
			}
		}
	}
	return nil, nil
}

func pickArgsValue(m map[string]any) (any, bool) {
	for _, k := range []string{"parameters", "params", "input"} {
		if v, ok := m[k]; ok {
			return v, true
		}
	}
	if v, ok := m["arguments"]; ok {
		return v, true
	}
	if v, ok := m["args"]; ok {
		if _, isMap := v.(map[string]any); isMap {
			return v, true
		}
		if _, isArr := v.([]any); !isArr {
			return v, true
		}
	}
	return nil, false
}

func pickToolWrapperArgs(x map[string]any) (any, bool) {
	for _, k := range []string{"parameters", "params", "input", "arguments"} {
		if v, ok := x[k]; ok {
			return v, true
		}
	}
	if v, ok := x["args"]; ok {
		if _, isMap := v.(map[string]any); isMap {
			return v, true
		}
	}
	return nil, false
}

func isCallEnvelopeOnly(x map[string]any) bool {
	for k := range x {
		switch k {
		case "name", "type", "id", "arguments", "parameters", "params", "args", "input":
			continue
		default:
			return false
		}
	}
	return true
}

func buildToolCallWithExtras(name string, args any, outer map[string]any) ([]ParsedToolCall, []string) {
	argsMap, err := argsToMap(args)
	if err != nil {
		return buildToolCallError(name, err)
	}
	for k, val := range outer {
		switch k {
		case "tool", "function", "name", "parameters", "params", "input", "arguments", "args", "type", "id":
			continue
		}
		if _, exists := argsMap[k]; !exists {
			argsMap[k] = val
		}
	}
	return marshalToolCall(name, argsMap)
}

func buildToolCall(name string, args any) ([]ParsedToolCall, []string) {
	m, err := argsToMap(args)
	if err != nil {
		return buildToolCallError(name, err)
	}
	return marshalToolCall(name, m)
}

func buildToolCallError(name string, err error) ([]ParsedToolCall, []string) {
	return []ParsedToolCall{{
		Tool:   strings.TrimSpace(strings.Trim(name, "`\"' ")),
		Args:   json.RawMessage(`{}`),
		ArgErr: err.Error(),
	}}, nil
}

func marshalToolCall(name string, args map[string]any) ([]ParsedToolCall, []string) {
	cleanName := strings.TrimSpace(strings.Trim(name, "`\"' "))
	if cleanName == "" {
		return nil, []string{"tool call is missing a tool name"}
	}
	raw, err := json.Marshal(args)
	if err != nil {
		return buildToolCallError(cleanName, fmt.Errorf("encoding arguments: %w", err))
	}
	return []ParsedToolCall{{Tool: cleanName, Args: raw}}, nil
}

func argsToMap(v any) (map[string]any, error) {
	switch a := v.(type) {
	case nil:
		return map[string]any{}, nil
	case map[string]any:
		out := make(map[string]any, len(a))
		for k, val := range a {
			out[k] = val
		}
		return out, nil
	case string:
		trimmed := strings.TrimSpace(a)
		if trimmed == "" {
			return map[string]any{}, nil
		}
		parsed, err := decodeJSONLoose(trimmed)
		if err != nil {
			return nil, fmt.Errorf("arguments string is not valid JSON")
		}
		if m, ok := parsed.(map[string]any); ok {
			return m, nil
		}
		return nil, fmt.Errorf("arguments must be a JSON object, got %s", jsonKind(parsed))
	default:
		return nil, fmt.Errorf("arguments must be a JSON object, got %s", jsonKind(v))
	}
}

func jsonKind(v any) string {
	switch v.(type) {
	case nil:
		return "null"
	case bool:
		return "boolean"
	case string:
		return "string"
	case json.Number, float64, int, int64:
		return "number"
	case []any:
		return "array"
	case map[string]any:
		return "object"
	default:
		return fmt.Sprintf("%T", v)
	}
}

// CleanResponseWithParsed removes tool-call blocks and reasoning tags from raw
// using the spans found during parsing.
func CleanResponseWithParsed(raw string, parsed toolParseResult) string {
	cleaned := raw
	spans := dedupeSpans(parsed.spans)
	sort.Slice(spans, func(i, j int) bool { return spans[i].start > spans[j].start })
	for _, sp := range spans {
		if sp.start < 0 {
			sp.start = 0
		}
		if sp.end > len(cleaned) {
			sp.end = len(cleaned)
		}
		if sp.start >= sp.end || sp.start > len(cleaned) {
			continue
		}
		cleaned = cleaned[:sp.start] + cleaned[sp.end:]
	}
	cleaned = reThoughtOpen.ReplaceAllString(cleaned, "")
	cleaned = reEmptyToolTag.ReplaceAllString(cleaned, "")
	cleaned = reEmptyFence.ReplaceAllString(cleaned, "")
	cleaned = reSpecialTokens.ReplaceAllString(cleaned, "")
	cleaned = strings.TrimSpace(cleaned)
	return cleaned
}

func dedupeSpans(spans []textSpan) []textSpan {
	if len(spans) < 2 {
		return spans
	}
	sort.Slice(spans, func(i, j int) bool {
		if spans[i].start == spans[j].start {
			return spans[i].end < spans[j].end
		}
		return spans[i].start < spans[j].start
	})
	out := spans[:0]
	for _, sp := range spans {
		if len(out) > 0 && out[len(out)-1].start == sp.start && out[len(out)-1].end == sp.end {
			continue
		}
		out = append(out, sp)
	}
	return out
}
