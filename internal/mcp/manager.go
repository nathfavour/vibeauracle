package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"sync"
	"time"

	"github.com/nathfavour/vibeauracle/tooling"
)

// Manager owns lazily-connected MCP clients and exposes their tools.
type Manager struct {
	cfgMu      sync.RWMutex
	cfg        *Config
	mu         sync.Mutex
	generation uint64
	clients    map[string]*Client
	// tool cache per server
	cache      map[string][]Tool
	cacheAt    map[string]time.Time
	lastErrs   map[string]error
	connecting map[string]chan struct{}
}

func NewManager(cfg *Config) *Manager {
	if cfg == nil {
		cfg = &Config{Servers: map[string]ServerConfig{}}
	}
	return &Manager{
		cfg:        cfg,
		clients:    map[string]*Client{},
		cache:      map[string][]Tool{},
		cacheAt:    map[string]time.Time{},
		lastErrs:   map[string]error{},
		connecting: map[string]chan struct{}{},
	}
}

// LoadManager loads server configuration from disk plus builtin presets.
func LoadManager() (*Manager, error) {
	cfg, err := LoadConfig()
	if err != nil {
		return nil, err
	}
	return NewManager(cfg), nil
}

func (m *Manager) Config() *Config {
	m.cfgMu.RLock()
	defer m.cfgMu.RUnlock()
	return m.cfg
}

func (m *Manager) ServerNames() []string { return m.Config().Names() }

func (m *Manager) ServerConfig(name string) (ServerConfig, bool) {
	s, ok := m.Config().Servers[name]
	return s, ok
}

// Reload swaps in the current on-disk configuration and drops live clients so
// newly added, updated, or removed servers take effect immediately.
func (m *Manager) Reload() error {
	cfg, err := LoadConfig()
	if err != nil {
		return err
	}
	m.mu.Lock()
	oldClients := m.clients
	m.cfgMu.Lock()
	m.cfg = cfg
	m.cfgMu.Unlock()
	m.generation++
	m.clients = map[string]*Client{}
	m.cache = map[string][]Tool{}
	m.cacheAt = map[string]time.Time{}
	m.lastErrs = map[string]error{}
	m.connecting = map[string]chan struct{}{}
	m.mu.Unlock()
	for _, c := range oldClients {
		_ = c.Close()
	}
	return nil
}

func (m *Manager) client(ctx context.Context, name string) (*Client, error) {
	cfg, ok := m.Config().Servers[name]
	if !ok {
		return nil, fmt.Errorf("unknown MCP server %q", name)
	}
	if cfg.Disabled {
		return nil, fmt.Errorf("MCP server %q is disabled", name)
	}

	m.mu.Lock()
	if c, ok := m.clients[name]; ok {
		m.mu.Unlock()
		return c, nil
	}
	if ch, ok := m.connecting[name]; ok {
		m.mu.Unlock()
		select {
		case <-ch:
		case <-ctx.Done():
			return nil, ctx.Err()
		}
		m.mu.Lock()
		c := m.clients[name]
		m.mu.Unlock()
		if c != nil {
			return c, nil
		}
		return nil, fmt.Errorf("MCP server %q failed to connect", name)
	}
	ch := make(chan struct{})
	m.connecting[name] = ch
	generation := m.generation
	m.mu.Unlock()

	c := NewClient(cfg)
	err := c.connect(ctx)

	m.mu.Lock()
	if m.connecting[name] == ch {
		delete(m.connecting, name)
	}
	stale := err == nil && m.generation != generation
	if err == nil && !stale {
		m.clients[name] = c
		m.lastErrs[name] = nil
	} else if err != nil {
		m.lastErrs[name] = err
	}
	close(ch)
	m.mu.Unlock()
	if stale {
		_ = c.Close()
		return nil, fmt.Errorf("MCP server %q configuration changed; retry", name)
	}
	if err != nil {
		return nil, err
	}
	return c, nil
}

// ListTools returns tools for one server or all servers when server=="".
func (m *Manager) ListTools(ctx context.Context, server string) (map[string][]Tool, error) {
	cfg := m.Config()
	names := cfg.Names()
	if server != "" {
		if _, ok := cfg.Servers[server]; !ok {
			return nil, fmt.Errorf("unknown MCP server %q", server)
		}
		names = []string{server}
	}

	type result struct {
		name  string
		tools []Tool
		err   error
	}
	results := make(chan result, len(names))
	var wg sync.WaitGroup
	for _, name := range names {
		if cfg.Servers[name].Disabled {
			continue
		}
		wg.Add(1)
		go func(name string) {
			defer wg.Done()
			tools, err := m.listServerTools(ctx, name)
			results <- result{name: name, tools: tools, err: err}
		}(name)
	}
	wg.Wait()
	close(results)

	out := map[string][]Tool{}
	var firstErr error
	for r := range results {
		m.mu.Lock()
		if r.err != nil {
			m.lastErrs[r.name] = r.err
		} else {
			m.lastErrs[r.name] = nil
		}
		m.mu.Unlock()
		if r.err != nil {
			if firstErr == nil {
				firstErr = fmt.Errorf("%s: %w", r.name, r.err)
			}
			continue
		}
		out[r.name] = r.tools
	}
	if server != "" && len(out) == 0 && firstErr != nil {
		return out, firstErr
	}
	return out, nil
}

func (m *Manager) listServerTools(ctx context.Context, name string) ([]Tool, error) {
	m.mu.Lock()
	if tools, ok := m.cache[name]; ok && time.Since(m.cacheAt[name]) < 30*time.Second {
		m.mu.Unlock()
		return tools, nil
	}
	m.mu.Unlock()

	c, err := m.client(ctx, name)
	if err != nil {
		return nil, err
	}
	tools, err := c.ListTools(ctx)
	if err != nil {
		return nil, err
	}
	m.mu.Lock()
	m.cache[name] = tools
	m.cacheAt[name] = time.Now()
	m.mu.Unlock()
	return tools, nil
}

func (m *Manager) Invalidate() {
	m.mu.Lock()
	defer m.mu.Unlock()
	m.cache = map[string][]Tool{}
	m.cacheAt = map[string]time.Time{}
}

// Errors returns the last connection error per server.
func (m *Manager) Errors() map[string]error {
	m.mu.Lock()
	defer m.mu.Unlock()
	out := map[string]error{}
	for k, v := range m.lastErrs {
		if v != nil {
			out[k] = v
		}
	}
	return out
}

// Resolve maps a user-supplied tool reference to (server, tool). Accepted
// forms: "mcp__server__tool", "server:tool", "server.tool", or bare tool name
// when it is unique across servers.
func (m *Manager) Resolve(ctx context.Context, ref string) (string, string, error) {
	if strings.HasPrefix(ref, "mcp__") {
		parts := strings.SplitN(ref, "__", 3)
		if len(parts) == 3 {
			return parts[1], parts[2], nil
		}
	}
	cfg := m.Config()
	for _, sep := range []string{":", "."} {
		if i := strings.Index(ref, sep); i > 0 {
			server := ref[:i]
			if _, ok := cfg.Servers[server]; ok {
				return server, ref[i+1:], nil
			}
		}
	}

	all, _ := m.ListTools(ctx, "")
	var servers []string
	for server, tools := range all {
		for _, t := range tools {
			if t.Name == ref {
				servers = append(servers, server)
				break
			}
		}
	}
	sort.Strings(servers)
	switch len(servers) {
	case 0:
		return "", "", fmt.Errorf("MCP tool %q not found", ref)
	case 1:
		return servers[0], ref, nil
	default:
		return "", "", fmt.Errorf("MCP tool %q exists on multiple servers (%s); use mcp__<server>__%s", ref, strings.Join(servers, ", "), ref)
	}
}

// Call invokes a tool on a specific server.
func (m *Manager) Call(ctx context.Context, server, tool string, args json.RawMessage) (*CallResult, error) {
	c, err := m.client(ctx, server)
	if err != nil {
		return nil, err
	}
	return c.CallTool(ctx, tool, args)
}

// CallRef resolves and invokes a tool reference.
func (m *Manager) CallRef(ctx context.Context, ref string, args json.RawMessage) (*CallResult, error) {
	server, tool, err := m.Resolve(ctx, ref)
	if err != nil {
		return nil, err
	}
	return m.Call(ctx, server, tool, args)
}

func (m *Manager) Close() error {
	m.mu.Lock()
	defer m.mu.Unlock()
	var firstErr error
	for _, c := range m.clients {
		if err := c.Close(); err != nil && firstErr == nil {
			firstErr = err
		}
	}
	m.clients = map[string]*Client{}
	m.cache = map[string][]Tool{}
	return firstErr
}

// PrefixTool builds the canonical deferred tool name for an MCP tool.
func PrefixTool(server, tool string) string {
	return "mcp__" + sanitize(server) + "__" + sanitize(tool)
}

func sanitize(s string) string {
	var b strings.Builder
	for _, r := range s {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z', r >= '0' && r <= '9', r == '_', r == '-':
			b.WriteRune(r)
		default:
			b.WriteByte('_')
		}
	}
	return b.String()
}

// ToolProvider exposes MCP server tools to the tooling registry.
type ToolProvider struct {
	m *Manager
}

func (m *Manager) ToolProvider() *ToolProvider {
	return &ToolProvider{m: m}
}

func (p *ToolProvider) Name() string { return "mcp" }

func (p *ToolProvider) Provide(ctx context.Context) ([]tooling.Tool, error) {
	all, _ := p.m.ListTools(ctx, "")
	var servers []string
	for s := range all {
		servers = append(servers, s)
	}
	sort.Strings(servers)
	var tools []tooling.Tool
	for _, server := range servers {
		for _, t := range all[server] {
			tools = append(tools, &ExternalTool{m: p.m, server: server, tool: t})
		}
	}
	tools = append(tools, p.m.metaTools()...)
	return tools, nil
}

type ExternalTool struct {
	m      *Manager
	server string
	tool   Tool
}

func (t *ExternalTool) Metadata() tooling.ToolMetadata {
	return tooling.ToolMetadata{
		Name:        PrefixTool(t.server, t.tool.Name),
		Description: t.tool.Description,
		Parameters:  t.tool.InputSchema,
		Source:      "mcp:" + t.server,
		Category:    tooling.CategoryMCP,
		Roles:       []tooling.AgentRole{tooling.RoleAll},
		Complexity:  4,
		Permissions: []tooling.Permission{tooling.PermNetwork},
		Deferred:    true,
	}
}

func (t *ExternalTool) Execute(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
	res, err := t.m.Call(ctx, t.server, t.tool.Name, args)
	if err != nil {
		return &tooling.ToolResult{Status: "error", Error: err, Content: err.Error()}, err
	}
	status := "success"
	if res.IsError {
		status = "error"
	}
	tr := &tooling.ToolResult{
		Status:  status,
		Content: res.Text(),
		Data:    res,
	}
	if res.StructuredContent != nil {
		tr.Data = res.StructuredContent
	}
	return tr, nil
}

// metaTools returns always-visible discovery/invocation tools so large MCP
// servers do not bloat the model prompt with every schema.
func (m *Manager) metaTools() []tooling.Tool {
	return []tooling.Tool{
		&mcpToolsTool{m: m},
		&mcpCallTool{m: m},
	}
}

type mcpToolsTool struct{ m *Manager }

func (t *mcpToolsTool) Metadata() tooling.ToolMetadata {
	return tooling.ToolMetadata{
		Name:        "mcp_tools",
		Description: "List tools available on connected MCP servers. Optionally pass server and tool to read a tool's full schema before calling mcp_call.",
		Source:      "mcp",
		Category:    tooling.CategoryMCP,
		Roles:       []tooling.AgentRole{tooling.RoleAll},
		Complexity:  2,
		Permissions: []tooling.Permission{tooling.PermNetwork},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"server": {"type": "string", "description": "Filter to one MCP server"},
				"tool": {"type": "string", "description": "Return the full JSON schema for one tool"}
			}
		}`),
	}
}

func (t *mcpToolsTool) Execute(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
	var in struct {
		Server string `json:"server"`
		Tool   string `json:"tool"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	all, err := t.m.ListTools(ctx, in.Server)
	if err != nil && len(all) == 0 {
		return &tooling.ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	if in.Server != "" && in.Tool != "" {
		for _, tl := range all[in.Server] {
			if tl.Name == in.Tool {
				b, _ := json.MarshalIndent(tl, "", "  ")
				return &tooling.ToolResult{Status: "success", Content: string(b), Data: tl}, nil
			}
		}
		return &tooling.ToolResult{Status: "error", Content: fmt.Sprintf("tool %q not found on %s", in.Tool, in.Server)}, fmt.Errorf("tool %q not found", in.Tool)
	}
	var sb strings.Builder
	var servers []string
	for s := range all {
		servers = append(servers, s)
	}
	sort.Strings(servers)
	total := 0
	for _, server := range servers {
		sb.WriteString(fmt.Sprintf("# %s (%d tools)\n", server, len(all[server])))
		for _, tl := range all[server] {
			desc := strings.SplitN(strings.TrimSpace(tl.Description), "\n", 2)[0]
			if len(desc) > 110 {
				desc = desc[:110] + "..."
			}
			sb.WriteString(fmt.Sprintf("- %s | %s\n", PrefixTool(server, tl.Name), desc))
			total++
		}
	}
	if total == 0 {
		sb.WriteString("No MCP tools available.")
	}
	return &tooling.ToolResult{Status: "success", Content: strings.TrimSpace(sb.String()), Data: all}, nil
}

type mcpCallTool struct{ m *Manager }

func (t *mcpCallTool) Metadata() tooling.ToolMetadata {
	return tooling.ToolMetadata{
		Name:        "mcp_call",
		Description: "Call a tool on a connected MCP server. Use server+tool or a full name like mcp__kylrix__list_workspaces. Read the schema with mcp_tools first for unfamiliar tools.",
		Source:      "mcp",
		Category:    tooling.CategoryMCP,
		Roles:       []tooling.AgentRole{tooling.RoleAll},
		Complexity:  4,
		Permissions: []tooling.Permission{tooling.PermNetwork},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"server": {"type": "string", "description": "MCP server name"},
				"tool": {"type": "string", "description": "Tool name on that server (or a full mcp__server__tool reference)"},
				"arguments": {"type": "object", "description": "Arguments object for the tool"}
			},
			"required": ["tool"]
		}`),
	}
}

func (t *mcpCallTool) Execute(ctx context.Context, args json.RawMessage) (*tooling.ToolResult, error) {
	var in struct {
		Server    string          `json:"server"`
		Tool      string          `json:"tool"`
		Arguments json.RawMessage `json:"arguments"`
	}
	if err := json.Unmarshal(args, &in); err != nil {
		return nil, err
	}
	server := in.Server
	tool := in.Tool
	if server == "" {
		var err error
		server, tool, err = t.m.Resolve(ctx, tool)
		if err != nil {
			return &tooling.ToolResult{Status: "error", Content: err.Error(), Error: err}, err
		}
	}
	res, err := t.m.Call(ctx, server, tool, in.Arguments)
	if err != nil {
		return &tooling.ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	status := "success"
	if res.IsError {
		status = "error"
	}
	return &tooling.ToolResult{Status: status, Content: res.Text(), Data: res}, nil
}
