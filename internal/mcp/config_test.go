package mcp

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func isolateConfigHome(t *testing.T) string {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VIBEAURA_NO_KYLRIX", "1")
	return home
}

func TestServerConfigCRUD(t *testing.T) {
	isolateConfigHome(t)
	path := GlobalConfigPath()

	if err := SaveServer(ServerConfig{
		Name:    "local-tools",
		Command: "npx",
		Args:    []string{"-y", "mcp-server"},
	}); err != nil {
		t.Fatalf("save stdio server: %v", err)
	}
	info, err := os.Stat(path)
	if err != nil {
		t.Fatalf("stat config: %v", err)
	}
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("config mode = %o, want 600", info.Mode().Perm())
	}

	if err := SaveServer(ServerConfig{
		Name: "remote-tools",
		URL:  "https://example.com/mcp",
	}); err != nil {
		t.Fatalf("save http server: %v", err)
	}
	if err := SaveServer(ServerConfig{
		Name:    "remote-tools",
		URL:     "https://example.com/mcp/v2",
		Token:   "test-token",
		Headers: map[string]string{"X-Test": "yes"},
	}); err != nil {
		t.Fatalf("update http server: %v", err)
	}

	servers, err := readConfigFile(path)
	if err != nil {
		t.Fatalf("read config: %v", err)
	}
	if len(servers) != 2 {
		t.Fatalf("server count = %d, want 2", len(servers))
	}
	local := servers["local-tools"]
	if local.Type != "stdio" || local.Command != "npx" || len(local.Args) != 2 {
		t.Fatalf("unexpected stdio config: %+v", local)
	}
	remote := servers["remote-tools"]
	if remote.Type != "http" || remote.URL != "https://example.com/mcp/v2" || remote.Token != "test-token" {
		t.Fatalf("unexpected updated http config: %+v", remote)
	}

	if err := RemoveServer("local-tools"); err != nil {
		t.Fatalf("remove server: %v", err)
	}
	servers, err = readConfigFile(path)
	if err != nil {
		t.Fatalf("read after remove: %v", err)
	}
	if _, ok := servers["local-tools"]; ok {
		t.Fatalf("removed server still present")
	}
	if _, ok := servers["remote-tools"]; !ok {
		t.Fatalf("remove dropped unrelated server")
	}
	if err := RemoveServer("local-tools"); err == nil || !strings.Contains(err.Error(), "not in") {
		t.Fatalf("second remove error = %v, want not found", err)
	}
}

func TestSaveServerRejectsCorruptConfigWithoutClobbering(t *testing.T) {
	isolateConfigHome(t)
	path := GlobalConfigPath()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte("{not json"), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := SaveServer(ServerConfig{Name: "new", Command: "echo"}); err == nil {
		t.Fatalf("save accepted corrupt config")
	}
	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if string(data) != "{not json" {
		t.Fatalf("corrupt config was overwritten: %q", data)
	}
}

func TestNormalizeServerConfig(t *testing.T) {
	if _, err := normalizeServerConfig(ServerConfig{}); err == nil {
		t.Fatalf("empty name accepted")
	}
	if _, err := normalizeServerConfig(ServerConfig{Name: "missing"}); err == nil {
		t.Fatalf("missing command/url accepted")
	}
	if _, err := normalizeServerConfig(ServerConfig{Name: "bad", Command: "echo", TimeoutSeconds: -1}); err == nil {
		t.Fatalf("negative timeout accepted")
	}
	if _, err := normalizeServerConfig(ServerConfig{Name: "bad-url", URL: "example.com/mcp"}); err == nil {
		t.Fatalf("scheme-less url accepted")
	}
	if _, err := normalizeServerConfig(ServerConfig{Name: "bad-scheme", URL: "ftp://example.com/mcp"}); err == nil {
		t.Fatalf("non-http url accepted")
	}
	stdio, err := normalizeServerConfig(ServerConfig{Name: " stdio ", Command: " echo "})
	if err != nil {
		t.Fatalf("normalize stdio: %v", err)
	}
	if stdio.Name != "stdio" || stdio.Type != "stdio" || stdio.Command != "echo" {
		t.Fatalf("unexpected stdio normalization: %+v", stdio)
	}
	httpCfg, err := normalizeServerConfig(ServerConfig{Name: "http", URL: " https://example.com/mcp "})
	if err != nil {
		t.Fatalf("normalize http: %v", err)
	}
	if httpCfg.Type != "http" || httpCfg.URL != "https://example.com/mcp" {
		t.Fatalf("unexpected http normalization: %+v", httpCfg)
	}
}

func TestManagerReloadPicksUpCRUD(t *testing.T) {
	isolateConfigHome(t)
	if err := SaveServer(ServerConfig{Name: "reload-a", Command: "echo"}); err != nil {
		t.Fatal(err)
	}
	mgr, err := LoadManager()
	if err != nil {
		t.Fatal(err)
	}
	defer mgr.Close()
	if _, ok := mgr.ServerConfig("reload-a"); !ok {
		t.Fatalf("initial manager missing reload-a")
	}

	if err := SaveServer(ServerConfig{Name: "reload-b", URL: "https://example.com/mcp"}); err != nil {
		t.Fatal(err)
	}
	if _, ok := mgr.ServerConfig("reload-b"); ok {
		t.Fatalf("manager saw new server before reload")
	}
	if err := mgr.Reload(); err != nil {
		t.Fatalf("reload: %v", err)
	}
	if _, ok := mgr.ServerConfig("reload-b"); !ok {
		t.Fatalf("manager missing reload-b after reload")
	}

	if err := RemoveServer("reload-a"); err != nil {
		t.Fatal(err)
	}
	if err := mgr.Reload(); err != nil {
		t.Fatalf("second reload: %v", err)
	}
	if _, ok := mgr.ServerConfig("reload-a"); ok {
		t.Fatalf("manager kept removed server after reload")
	}
}
