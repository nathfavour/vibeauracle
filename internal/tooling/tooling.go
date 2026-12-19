package tooling

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"unicode/utf8"
)

const maxToolOutputBytes = 64 << 10

// truncateToolOutput clips oversized tool output while keeping valid UTF-8.
func truncateToolOutput(s string, maxBytes int) (string, bool) {
	if maxBytes <= 0 || len(s) <= maxBytes {
		return s, false
	}
	cut := maxBytes
	for cut > 0 && !utf8.RuneStart(s[cut]) {
		cut--
	}
	return s[:cut] + fmt.Sprintf("\n... [truncated %d bytes]", len(s)-cut), true
}

// cappedBuffer discards bytes past its limit instead of growing without bound.
type cappedBuffer struct {
	mu        sync.Mutex
	buf       bytes.Buffer
	limit     int
	truncated bool
}

func (c *cappedBuffer) Write(p []byte) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	original := len(p)
	if c.limit > 0 {
		remain := c.limit - c.buf.Len()
		if remain <= 0 {
			c.truncated = true
			return original, nil
		}
		if len(p) > remain {
			p = p[:remain]
			c.truncated = true
		}
	}
	c.buf.Write(p)
	return original, nil
}

func (c *cappedBuffer) String() string {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.buf.String()
}

// Tool represents a programmable interface that can be exposed to a model.
type Tool interface {
	Metadata() ToolMetadata
	Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error)
}

// ToolCategory defines the operational domain of a tool.
type ToolCategory string

const (
	CategoryFileSystem ToolCategory = "filesystem" // CRUD operations on files
	CategoryAnalysis   ToolCategory = "analysis"   // Static analysis, linting, reading
	CategorySystem     ToolCategory = "system"     // OS-level interaction (shell, env)
	CategoryNetwork    ToolCategory = "network"    // HTTP, P2P, Sockets
	CategoryCoding     ToolCategory = "coding"     // AST manipulation, refactoring
	CategorySecurity   ToolCategory = "security"   // Keys, encryption, permissions
	CategoryMemory     ToolCategory = "memory"     // RAG, Vector Search, Recall
	CategoryDevOps     ToolCategory = "devops"     // Docker, Git, CI/CD
	CategoryMCP        ToolCategory = "mcp"        // External Model Context Protocol tools
)

// AgentRole defines the persona/stage for which this tool is relevant.
type AgentRole string

const (
	RoleArchitect       AgentRole = "architect"        // High-level planning, discovery
	RoleEngineer        AgentRole = "engineer"         // Implementation, debugging, scripting
	RoleCoder           AgentRole = "coder"            // Low-level file editing, syntax fixing
	RoleSecurityOfficer AgentRole = "security_officer" // Auditing, sensitive file access
	RoleQA              AgentRole = "qa"               // Testing, validation, linting
	RoleResearcher      AgentRole = "researcher"       // Web search, doc reading
	RoleAll             AgentRole = "*"                // Universal access
)

// ToolMetadata holds detailed information about a tool for agentic reasoning.
type ToolMetadata struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	Parameters  json.RawMessage `json:"parameters"` // JSON Schema
	Permissions []Permission    `json:"permissions"`
	Source      string          `json:"source"`

	// Enhanced fields for multi-layered agents
	Category   ToolCategory `json:"category"`
	Roles      []AgentRole  `json:"roles"`      // Which agent personas should see this?
	Complexity int          `json:"complexity"` // 1-10 estimation of cognitive load

	// Deferred tools are callable by name but omitted from the full prompt
	// schema dump to keep context lean; meta tools discover/invoke them.
	Deferred bool `json:"deferred,omitempty"`
}

// ToolResult is a structured response enabling agentic reflection.
type ToolResult struct {
	Content   string                 `json:"content"`             // The primary textual output
	Data      interface{}            `json:"data,omitempty"`      // Structured data for programmatical use
	Status    string                 `json:"status"`              // "success", "error", "partial"
	Artifacts []string               `json:"artifacts,omitempty"` // List of files created/modified
	Error     error                  `json:"-"`                   // Go error for internal handling
	Meta      map[string]interface{} `json:"meta,omitempty"`      // Extra context (latency, confidence)
}

// Permission represents a capability required by a tool.
type Permission string

const (
	PermRead      Permission = "read"
	PermWrite     Permission = "write"
	PermExecute   Permission = "execute"
	PermNetwork   Permission = "network"
	PermSensitive Permission = "sensitive" // Access to passwords, keys, etc.
)

// ToolProvider is an interface for sources that provide a set of tools.
type ToolProvider interface {
	Name() string
	Provide(ctx context.Context) ([]Tool, error)
}

// Registry manages the set of available tools from various providers.
type Registry struct {
	providers []ToolProvider
	tools     map[string]Tool
	static    map[string]Tool
	mu        sync.RWMutex
	revision  uint64

	promptMu     sync.Mutex
	defsRevision uint64
	defsValid    bool
	defsCache    string
}

func NewRegistry() *Registry {
	return &Registry{
		tools:  make(map[string]Tool),
		static: make(map[string]Tool),
	}
}

func (r *Registry) RegisterProvider(p ToolProvider) {
	r.mu.Lock()
	r.providers = append(r.providers, p)
	r.mu.Unlock()
}

func (r *Registry) Sync(ctx context.Context) error {
	providers := make([]ToolProvider, 0, len(r.providers))
	r.mu.RLock()
	providers = append(providers, r.providers...)
	r.mu.RUnlock()

	type result struct {
		tools []Tool
		err   error
	}
	results := make([]result, len(providers))
	var wg sync.WaitGroup
	for i, p := range providers {
		wg.Add(1)
		go func(i int, p ToolProvider) {
			defer wg.Done()
			tools, err := p.Provide(ctx)
			results[i] = result{tools: tools, err: err}
		}(i, p)
	}
	wg.Wait()

	next := make(map[string]Tool)
	r.mu.RLock()
	for name, t := range r.static {
		next[name] = t
	}
	r.mu.RUnlock()
	loaded := false
	var firstErr error
	for i, res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("provider %s failed: %w", providers[i].Name(), res.err)
			}
			continue
		}
		loaded = true
		for _, t := range res.tools {
			next[t.Metadata().Name] = t
		}
	}
	if !loaded && firstErr != nil {
		return firstErr
	}
	r.mu.Lock()
	r.tools = next
	r.revision++
	r.mu.Unlock()
	return nil
}

func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	name := t.Metadata().Name
	r.tools[name] = t
	r.static[name] = t
	r.revision++
}

func (r *Registry) Get(name string) (Tool, bool) {
	r.mu.RLock()
	defer r.mu.RUnlock()
	t, ok := r.tools[name]
	return t, ok
}

func (r *Registry) List() []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()
	list := make([]Tool, 0, len(r.tools))
	for _, t := range r.tools {
		list = append(list, t)
	}
	sort.Slice(list, func(i, j int) bool { return list[i].Metadata().Name < list[j].Metadata().Name })
	return list
}

// MCPTool matches the official Model Context Protocol tool definition.
type MCPTool struct {
	Name        string          `json:"name"`
	Description string          `json:"description"`
	InputSchema json.RawMessage `json:"inputSchema"`
}

// ToMCP converts a tool to an MCP-compliant structure.
func ToMCP(t Tool) MCPTool {
	m := t.Metadata()
	return MCPTool{
		Name:        m.Name,
		Description: m.Description,
		InputSchema: m.Parameters,
	}
}

// GetPromptDefinitions returns a human-readable or machine-parsable definition
// of all tools to be injected into a model's prompt.
// GetPromptDefinitions returns a detailed, schema-rich definition of all tools
// to be injected into a model's prompt, ensuring the agent knows EXACTLY how to use them.
// Search returns tools matching the query (name/desc/category).
func (r *Registry) Search(query string) []Tool {
	r.mu.RLock()
	defer r.mu.RUnlock()

	query = strings.ToLower(query)
	var matches []Tool

	for _, t := range r.tools {
		m := t.Metadata()
		if strings.Contains(strings.ToLower(m.Name), query) ||
			strings.Contains(strings.ToLower(m.Description), query) ||
			strings.Contains(strings.ToLower(string(m.Category)), query) {
			matches = append(matches, t)
		}
	}
	return matches
}

// GetPromptDefinitions returns a schema-rich definition.
// If subset is nil, returns all. If subset is provided, returns only those tools.
func (r *Registry) GetPromptDefinitions(subset []string) string {
	cacheable := len(subset) == 0
	if cacheable {
		r.promptMu.Lock()
		defer r.promptMu.Unlock()
		r.mu.RLock()
		if r.defsValid && r.defsRevision == r.revision {
			cached := r.defsCache
			r.mu.RUnlock()
			return cached
		}
		revision := r.revision
		result := r.buildPromptDefinitions(nil)
		r.mu.RUnlock()
		r.mu.Lock()
		r.defsCache = result
		r.defsRevision = revision
		r.defsValid = true
		r.mu.Unlock()
		return result
	}
	r.mu.RLock()
	defer r.mu.RUnlock()
	return r.buildPromptDefinitions(subset)
}

// buildPromptDefinitions renders prompt definitions; caller holds r.mu.
func (r *Registry) buildPromptDefinitions(subset []string) string {
	targets, deferred := r.promptTargetsLocked(subset)

	// Deterministic ordering keeps prompts cache-friendly and diffable.
	sort.Slice(targets, func(i, j int) bool { return targets[i].Metadata().Name < targets[j].Metadata().Name })
	sort.Strings(deferred)

	var sb strings.Builder
	for _, t := range targets {
		m := t.Metadata()
		fmt.Fprintf(&sb, "## Tool: %s\n%s\n", m.Name, m.Description)
		if len(m.Parameters) > 0 {
			var compact bytes.Buffer
			if err := json.Compact(&compact, m.Parameters); err == nil {
				fmt.Fprintf(&sb, "Parameters: %s\n", compact.String())
			} else {
				fmt.Fprintf(&sb, "Parameters: %s\n", strings.TrimSpace(string(m.Parameters)))
			}
		}
		sb.WriteString("---\n")
	}
	if len(deferred) > 0 {
		sb.WriteString("## Deferred tools (use sys_tool_wand search or mcp_tools to discover)\n")
		sb.WriteString(strings.Join(deferred, ", "))
		sb.WriteString("\n---\n")
	}
	return sb.String()
}

// GetCompactPromptDefinitions renders a dense, low-token tool listing for
// small or weak models. Parameter summaries keep names, types and required
// markers instead of full JSON Schemas.
func (r *Registry) GetCompactPromptDefinitions(subset []string) string {
	r.mu.RLock()
	defer r.mu.RUnlock()

	targets, deferred := r.promptTargetsLocked(subset)
	sort.Slice(targets, func(i, j int) bool { return targets[i].Metadata().Name < targets[j].Metadata().Name })

	var sb strings.Builder
	for _, t := range targets {
		m := t.Metadata()
		desc := oneLine(m.Description)
		if len([]rune(desc)) > 64 {
			desc = string([]rune(desc)[:61]) + "..."
		}
		if params := summarizeToolParams(m.Parameters); params != "" {
			fmt.Fprintf(&sb, "- %s(%s): %s\n", m.Name, params, desc)
		} else {
			fmt.Fprintf(&sb, "- %s: %s\n", m.Name, desc)
		}
	}
	if len(deferred) > 0 {
		fmt.Fprintf(&sb, "More tools are available (%d hidden); discover with sys_tool_wand {action:\"search\",query:\"...\"} or mcp_tools.\n", len(deferred))
	}
	return sb.String()
}

func (r *Registry) promptTargetsLocked(subset []string) ([]Tool, []string) {
	var targets []Tool
	var deferred []string
	if len(subset) == 0 {
		for _, t := range r.tools {
			m := t.Metadata()
			if m.Deferred {
				deferred = append(deferred, m.Name)
				continue
			}
			targets = append(targets, t)
		}
	} else {
		for _, name := range subset {
			if t, ok := r.tools[name]; ok {
				targets = append(targets, t)
			}
		}
	}
	return targets, deferred
}

func oneLine(s string) string {
	return strings.Join(strings.Fields(s), " ")
}

func summarizeToolParams(raw json.RawMessage) string {
	if len(bytes.TrimSpace(raw)) == 0 {
		return ""
	}
	var schema struct {
		Type       any                       `json:"type"`
		Properties map[string]map[string]any `json:"properties"`
		Required   []string                  `json:"required"`
	}
	if err := json.Unmarshal(raw, &schema); err != nil || len(schema.Properties) == 0 {
		return ""
	}
	req := make(map[string]bool, len(schema.Required))
	for _, name := range schema.Required {
		req[name] = true
	}
	names := make([]string, 0, len(schema.Properties))
	for name := range schema.Properties {
		names = append(names, name)
	}
	sort.Strings(names)

	var parts []string
	for _, name := range names {
		prop := schema.Properties[name]
		typ := compactType(prop["type"])
		if typ == "" {
			typ = "any"
		}
		if enumVals, ok := prop["enum"].([]any); ok && len(enumVals) > 0 && len(enumVals) <= 5 {
			var vals []string
			for _, v := range enumVals {
				vals = append(vals, fmt.Sprint(v))
			}
			typ += "[" + strings.Join(vals, "|") + "]"
		}
		marker := ""
		if req[name] {
			marker = "*"
		}
		parts = append(parts, name+":"+typ+marker)
	}
	return strings.Join(parts, ", ")
}

func compactType(v any) string {
	switch t := v.(type) {
	case string:
		switch t {
		case "string":
			return "str"
		case "integer":
			return "int"
		case "number":
			return "num"
		case "boolean":
			return "bool"
		case "array":
			return "arr"
		case "object":
			return "obj"
		default:
			return t
		}
	case []any:
		var out []string
		for _, item := range t {
			if s, ok := item.(string); ok {
				out = append(out, compactType(s))
			}
		}
		return strings.Join(out, "|")
	default:
		return ""
	}
}

// CoreTools returns the list of names for "always-on" tools.
func CoreTools() []string {
	return []string{
		"sys_read_file",
		"sys_write_file",
		"sys_shell_exec", // Engineers need this
		"sys_tool_wand",  // The Handshake
		"sys_info",       // Situational awareness
		"scm_status",     // Source control awareness
		"scm_commit",     // Automation
	}
}
