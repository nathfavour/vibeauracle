package mcp

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
)

// EnvMap accepts either {"K":"V"} or ["K=V"] in JSON.
type EnvMap map[string]string

func (e *EnvMap) UnmarshalJSON(data []byte) error {
	if len(data) == 0 || string(data) == "null" {
		return nil
	}
	var m map[string]string
	if err := json.Unmarshal(data, &m); err == nil {
		*e = m
		return nil
	}
	var list []string
	if err := json.Unmarshal(data, &list); err != nil {
		return fmt.Errorf("env must be an object or list of K=V strings")
	}
	out := make(map[string]string, len(list))
	for _, kv := range list {
		k, v, ok := strings.Cut(kv, "=")
		if !ok {
			continue
		}
		out[k] = v
	}
	*e = out
	return nil
}

// ServerConfig describes one MCP server. Both stdio and Streamable HTTP are supported.
type ServerConfig struct {
	Name           string            `json:"-"`
	Type           string            `json:"type,omitempty"` // stdio (default), http, streamable-http
	Command        string            `json:"command,omitempty"`
	Args           []string          `json:"args,omitempty"`
	Env            EnvMap            `json:"env,omitempty"`
	URL            string            `json:"url,omitempty"`
	Headers        map[string]string `json:"headers,omitempty"`
	Token          string            `json:"token,omitempty"`
	TimeoutSeconds int               `json:"timeout,omitempty"`
	Disabled       bool              `json:"disabled,omitempty"`
}

func (s ServerConfig) IsHTTP() bool {
	if s.URL != "" {
		return true
	}
	switch strings.ToLower(s.Type) {
	case "http", "streamable-http", "streamable_http", "sse":
		return true
	}
	return false
}

func (s ServerConfig) ResolvedEnv() map[string]string {
	out := make(map[string]string, len(s.Env))
	for k, v := range s.Env {
		out[k] = os.ExpandEnv(v)
	}
	return out
}

func (s ServerConfig) ResolvedHeaders() map[string]string {
	out := make(map[string]string, len(s.Headers)+1)
	for k, v := range s.Headers {
		out[k] = os.ExpandEnv(v)
	}
	if s.Token != "" && out["Authorization"] == "" {
		out["Authorization"] = "Bearer " + os.ExpandEnv(s.Token)
	}
	return out
}

func (s ServerConfig) Endpoint() string {
	if s.IsHTTP() {
		return s.URL
	}
	if len(s.Args) > 0 {
		return s.Command + " " + strings.Join(s.Args, " ")
	}
	return s.Command
}

// Config is the merged view of global, project and builtin MCP servers.
type Config struct {
	GlobalPath  string
	ProjectPath string
	Servers     map[string]ServerConfig
}

type configFile struct {
	MCPServers map[string]ServerConfig `json:"mcpServers"`
}

// GlobalConfigPath returns ~/.vibeauracle/mcp.json.
func GlobalConfigPath() string {
	home, err := os.UserHomeDir()
	if err != nil {
		return "mcp.json"
	}
	return filepath.Join(home, ".vibeauracle", "mcp.json")
}

// KylrixMCPURL is the hosted Streamable HTTP endpoint.
func KylrixMCPURL() string {
	if u := os.Getenv("KYLRIX_MCP_URL"); u != "" {
		return u
	}
	if u := os.Getenv("KYLRIX_URL"); u != "" {
		return strings.TrimRight(u, "/") + "/mcp"
	}
	return "https://kylrix.tech/mcp"
}

// KylrixToken resolves a Kylrix bearer token from env or the official CLI's
// local credential store. It returns "" when unauthenticated.
func KylrixToken() string {
	for _, key := range []string{"KYLRIX_TOKEN", "KYLRIX_PAT", "KYLRIX_API_TOKEN"} {
		if v := strings.TrimSpace(os.Getenv(key)); v != "" {
			return v
		}
	}
	home, err := os.UserHomeDir()
	if err != nil {
		return ""
	}
	raw, err := os.ReadFile(filepath.Join(home, ".kylrix", "config.json"))
	if err != nil {
		return ""
	}
	var doc map[string]any
	if json.Unmarshal(raw, &doc) != nil {
		return ""
	}
	if tok, ok := doc["token"].(string); ok && tok != "" {
		return tok
	}
	// Prefer the active server/account, then fall back to any stored token.
	if servers, ok := doc["servers"].(map[string]any); ok {
		cur, _ := doc["currentServer"].(string)
		order := []string{cur}
		for name := range servers {
			if name != cur {
				order = append(order, name)
			}
		}
		for _, sname := range order {
			srv, ok := servers[sname].(map[string]any)
			if !ok {
				continue
			}
			accounts, ok := srv["accounts"].(map[string]any)
			if !ok {
				continue
			}
			active, _ := srv["activeAccountId"].(string)
			if acct, ok := accounts[active].(map[string]any); ok {
				if tok, _ := acct["token"].(string); tok != "" {
					return tok
				}
			}
			for _, v := range accounts {
				if acct, ok := v.(map[string]any); ok {
					if tok, _ := acct["token"].(string); tok != "" {
						return tok
					}
				}
			}
		}
	}
	return ""
}

// BuiltinKylrix returns the built-in kylrix server preset.
func BuiltinKylrix() ServerConfig {
	return ServerConfig{
		Name:           "kylrix",
		Type:           "http",
		URL:            KylrixMCPURL(),
		Token:          KylrixToken(),
		TimeoutSeconds: 60,
	}
}

func readConfigFile(path string) (map[string]ServerConfig, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		if os.IsNotExist(err) {
			return map[string]ServerConfig{}, nil
		}
		return nil, err
	}
	var cf configFile
	if err := json.Unmarshal(raw, &cf); err != nil {
		return nil, fmt.Errorf("parsing %s: %w", path, err)
	}
	if cf.MCPServers == nil {
		// Also accept a flat {name: config} document.
		var flat map[string]ServerConfig
		if err := json.Unmarshal(raw, &flat); err == nil && len(flat) > 0 {
			cf.MCPServers = flat
		}
	}
	if cf.MCPServers == nil {
		cf.MCPServers = map[string]ServerConfig{}
	}
	for name, s := range cf.MCPServers {
		s.Name = name
		cf.MCPServers[name] = s
	}
	return cf.MCPServers, nil
}

// LoadConfig merges builtin presets, global config and project configs.
func LoadConfig() (*Config, error) {
	cfg := &Config{Servers: map[string]ServerConfig{}}

	if os.Getenv("VIBEAURA_NO_KYLRIX") == "" {
		k := BuiltinKylrix()
		cfg.Servers[k.Name] = k
	}

	globalPath := GlobalConfigPath()
	cfg.GlobalPath = globalPath
	global, err := readConfigFile(globalPath)
	if err != nil {
		return nil, err
	}
	for k, v := range global {
		cfg.Servers[k] = v
	}

	cwd, err := os.Getwd()
	if err == nil {
		for _, rel := range []string{filepath.Join(".vibeauracle", "mcp.json"), ".mcp.json"} {
			p := filepath.Join(cwd, rel)
			if _, statErr := os.Stat(p); statErr != nil {
				continue
			}
			if cfg.ProjectPath == "" {
				cfg.ProjectPath = p
			}
			servers, err := readConfigFile(p)
			if err != nil {
				return nil, err
			}
			for k, v := range servers {
				cfg.Servers[k] = v
			}
		}
	}

	// If the user explicitly configured kylrix without a token, fill it from
	// the local credential store when available.
	if k, ok := cfg.Servers["kylrix"]; ok && k.Token == "" && len(k.Headers) == 0 {
		if tok := KylrixToken(); tok != "" {
			k.Token = tok
			cfg.Servers["kylrix"] = k
		}
	}
	return cfg, nil
}

func (c *Config) Names() []string {
	names := make([]string, 0, len(c.Servers))
	for name := range c.Servers {
		names = append(names, name)
	}
	sort.Strings(names)
	return names
}

// SaveServer writes or updates a server in the global config file.
func SaveServer(cfg ServerConfig) error {
	path := GlobalConfigPath()
	existing, err := readConfigFile(path)
	if err != nil {
		existing = map[string]ServerConfig{}
	}
	name := cfg.Name
	if name == "" {
		return fmt.Errorf("server name is required")
	}
	existing[name] = cfg
	return writeConfigFile(path, existing)
}

func RemoveServer(name string) error {
	path := GlobalConfigPath()
	existing, err := readConfigFile(path)
	if err != nil {
		return err
	}
	delete(existing, name)
	return writeConfigFile(path, existing)
}

func writeConfigFile(path string, servers map[string]ServerConfig) error {
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		return err
	}
	out := configFile{MCPServers: map[string]ServerConfig{}}
	for name, s := range servers {
		out.MCPServers[name] = s
	}
	data, err := json.MarshalIndent(out, "", "  ")
	if err != nil {
		return err
	}
	data = append(data, '\n')
	return os.WriteFile(path, data, 0o600)
}
