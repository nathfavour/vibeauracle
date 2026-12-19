package main

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/charmbracelet/bubbles/viewport"
	"github.com/nathfavour/vibeauracle/reactor"
)

func isolatedMCPModel(t *testing.T) *model {
	t.Helper()
	home := t.TempDir()
	t.Setenv("HOME", home)
	t.Setenv("USERPROFILE", home)
	t.Setenv("VIBEAURA_NO_KYLRIX", "1")
	vp := viewport.New(60, 12)
	return &model{viewport: vp, md: reactor.NewMarkdownRenderer(vp.Width, "dark")}
}

func mcpConfigText(t *testing.T) string {
	t.Helper()
	home, err := os.UserHomeDir()
	if err != nil {
		t.Fatal(err)
	}
	data, err := os.ReadFile(filepath.Join(home, ".vibeauracle", "mcp.json"))
	if os.IsNotExist(err) {
		return ""
	}
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func TestMCPCommandAddRemove(t *testing.T) {
	m := isolatedMCPModel(t)

	_, _ = m.handleMcpCommand([]string{"/mcp", "/add", "demo", "python3", "/tmp/fake.py"})
	cfg := mcpConfigText(t)
	if !strings.Contains(cfg, `"demo"`) || !strings.Contains(cfg, `"python3"`) {
		t.Fatalf("add did not persist server:\n%s", cfg)
	}
	if joined := strings.Join(m.messages, "\n"); !strings.Contains(stripANSI(joined), "MCP ADDED") {
		t.Fatalf("missing add confirmation: %s", stripANSI(joined))
	}

	_, _ = m.handleMcpCommand([]string{"/mcp", "/remove", "demo"})
	cfg = mcpConfigText(t)
	if strings.Contains(cfg, `"demo"`) {
		t.Fatalf("remove did not delete server:\n%s", cfg)
	}
	if joined := strings.Join(m.messages, "\n"); !strings.Contains(stripANSI(joined), "MCP REMOVED") {
		t.Fatalf("missing remove confirmation: %s", stripANSI(joined))
	}

	_, _ = m.handleMcpCommand([]string{"/mcp", "/remove", "demo"})
	if joined := strings.Join(m.messages, "\n"); !strings.Contains(stripANSI(joined), "MCP REMOVE FAILED") {
		t.Fatalf("missing remove failure: %s", stripANSI(joined))
	}
}

func TestMCPAddHTTPRequiresURL(t *testing.T) {
	m := isolatedMCPModel(t)

	_, _ = m.handleMcpCommand([]string{"/mcp", "/add", "bad", "http"})
	cfg := mcpConfigText(t)
	if strings.Contains(cfg, `"bad"`) {
		t.Fatalf("incomplete http add persisted server:\n%s", cfg)
	}
	if joined := strings.Join(m.messages, "\n"); !strings.Contains(stripANSI(joined), "Usage: /mcp /add") {
		t.Fatalf("missing usage output: %s", stripANSI(joined))
	}
}
