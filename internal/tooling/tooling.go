package tooling

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"

	"github.com/nathfavour/vibeauracle/sys"
)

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
	mu        sync.RWMutex
}

func NewRegistry() *Registry {
	return &Registry{
		tools: make(map[string]Tool),
	}
}

func (r *Registry) RegisterProvider(p ToolProvider) {
	r.providers = append(r.providers, p)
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
	var firstErr error
	for i, res := range results {
		if res.err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("provider %s failed: %w", providers[i].Name(), res.err)
			}
			continue
		}
		for _, t := range res.tools {
			next[t.Metadata().Name] = t
		}
	}
	if len(next) == 0 && firstErr != nil {
		return firstErr
	}
	r.mu.Lock()
	r.tools = next
	r.mu.Unlock()
	return nil
}

func (r *Registry) Register(t Tool) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.tools[t.Metadata().Name] = t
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
	var list []Tool
	for _, t := range r.tools {
		list = append(list, t)
	}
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

// DefaultRegistry creates a registry populated with core system tools.
func DefaultRegistry(f sys.FS, m *sys.Monitor, guard *SecurityGuard) *Registry {
	r := NewRegistry()

	tools := []Tool{
		NewReadFileTool(f),
		NewWriteFileTool(f),
		NewPatchTool(f),
		NewListFilesTool(f),
		NewTraversalTool(f),
		&ShellExecTool{},
		NewSystemInfoTool(m),
		&FetchURLTool{},
	}

	for _, t := range tools {
		if guard != nil {
			r.Register(WrapWithSecurity(t, guard))
		} else {
			r.Register(t)
		}
	}

	return r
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
	r.mu.RLock()
	defer r.mu.RUnlock()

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

	// Deterministic ordering keeps prompts cache-friendly and diffable.
	sort.Slice(targets, func(i, j int) bool { return targets[i].Metadata().Name < targets[j].Metadata().Name })
	sort.Strings(deferred)

	var sb strings.Builder
	for _, t := range targets {
		m := t.Metadata()
		fmt.Fprintf(&sb, "## Tool: %s (Category: %s, Complexity: %d/10)\n", m.Name, m.Category, m.Complexity)
		fmt.Fprintf(&sb, "Description: %s\n", m.Description)
		if len(m.Parameters) > 0 {
			fmt.Fprintf(&sb, "Parameters (JSON Schema): %s\n", string(m.Parameters))
		}
		if len(m.Permissions) > 0 {
			fmt.Fprintf(&sb, "Required Permissions: %v\n", m.Permissions)
		}
		sb.WriteString("---\n")
	}
	if len(deferred) > 0 {
		sb.WriteString("## Deferred MCP tools (use mcp_tools to inspect, mcp_call to invoke)\n")
		sb.WriteString(strings.Join(deferred, ", "))
		sb.WriteString("\n---\n")
	}
	return sb.String()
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
