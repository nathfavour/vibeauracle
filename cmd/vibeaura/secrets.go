package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	"github.com/nathfavour/vibeauracle/mcp"
)

// fetchKylrixVaultEnvText is overridable in tests.
var fetchKylrixVaultEnvText = func(ctx context.Context, id string) (string, error) {
	mgr, err := mcp.LoadManager()
	if err != nil {
		return "", err
	}
	defer mgr.Close()
	if mcp.KylrixToken() == "" {
		return "", fmt.Errorf("no Kylrix credentials found; set KYLRIX_TOKEN or log in with the kylrix CLI")
	}
	raw, err := json.Marshal(map[string]any{"id": id, "format": "env"})
	if err != nil {
		return "", err
	}
	res, err := mgr.CallRef(ctx, "mcp__kylrix__get_vault_item", raw)
	if err != nil {
		return "", err
	}
	if res.IsError {
		return "", fmt.Errorf("kylrix get_vault_item failed: %s", strings.TrimSpace(res.Text()))
	}
	return res.Text(), nil
}

func findDotEnv(start string) string {
	dir, err := filepath.Abs(start)
	if err != nil {
		return ""
	}
	for {
		p := filepath.Join(dir, ".env")
		if info, err := os.Stat(p); err == nil && !info.IsDir() {
			return p
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			return ""
		}
		dir = parent
	}
}

func parseDotEnv(src string) map[string]string {
	out := map[string]string{}
	for _, raw := range strings.Split(src, "\n") {
		line := strings.TrimSpace(strings.TrimSuffix(raw, "\r"))
		if line == "" || strings.HasPrefix(line, "#") {
			continue
		}
		if strings.HasPrefix(line, "export ") {
			line = strings.TrimSpace(strings.TrimPrefix(line, "export "))
		}
		key, val, ok := strings.Cut(line, "=")
		if !ok {
			continue
		}
		key = strings.TrimSpace(key)
		if key == "" {
			continue
		}
		val = strings.TrimSpace(val)
		if len(val) >= 2 && ((val[0] == '"' && val[len(val)-1] == '"') || (val[0] == '\'' && val[len(val)-1] == '\'')) {
			val = val[1 : len(val)-1]
		}
		out[key] = val
	}
	return out
}

// loadDotEnv reads the nearest .env (cwd upwards) and fills unset process env
// keys. It only carries configuration such as SECRET_ID; vault values are
// resolved at runtime by hydrateEnvSecrets.
func loadDotEnv(start string) {
	path := findDotEnv(start)
	if path == "" {
		return
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return
	}
	for k, v := range parseDotEnv(string(raw)) {
		if v == "" {
			continue
		}
		if os.Getenv(k) == "" {
			_ = os.Setenv(k, v)
		}
	}
}

func configuredSecretIDs() []string {
	seen := map[string]bool{}
	var ids []string
	for _, key := range []string{"SECRET_ID", "SECRETS_ID"} {
		for _, part := range strings.FieldsFunc(os.Getenv(key), func(r rune) bool {
			return r == ',' || r == ' ' || r == '\t' || r == '\n' || r == '\r'
		}) {
			part = strings.TrimSpace(part)
			if part != "" && !seen[part] {
				seen[part] = true
				ids = append(ids, part)
			}
		}
	}
	return ids
}

func envFromVaultResponse(text string) (map[string]string, error) {
	text = strings.TrimSpace(text)
	if text == "" {
		return nil, fmt.Errorf("empty vault response")
	}
	var doc struct {
		EnvText           string          `json:"envText"`
		StructuredContent json.RawMessage `json:"structuredContent"`
	}
	if err := json.Unmarshal([]byte(text), &doc); err != nil {
		return nil, fmt.Errorf("invalid vault response JSON")
	}
	envText := doc.EnvText
	if envText == "" && len(doc.StructuredContent) > 0 {
		var inner struct {
			EnvText string `json:"envText"`
		}
		if json.Unmarshal(doc.StructuredContent, &inner) == nil {
			envText = inner.EnvText
		}
	}
	if envText == "" {
		return nil, fmt.Errorf("vault item has no envText; is it an env item?")
	}
	env := parseDotEnv(envText)
	if len(env) == 0 {
		return nil, fmt.Errorf("vault item envText contained no KEY=value entries")
	}
	return env, nil
}

// hydrateEnvSecrets dynamically resolves Kylrix vault items named by SECRET_ID
// (or SECRETS_ID) into process environment variables. Secret values are never
// written to disk or logged.
func hydrateEnvSecrets(ctx context.Context) ([]string, error) {
	if ctx == nil {
		ctx = context.Background()
	}
	loadDotEnv(".")
	ids := configuredSecretIDs()
	if len(ids) == 0 {
		return nil, nil
	}
	var loaded []string
	seenKeys := map[string]bool{}
	for _, id := range ids {
		callCtx, cancel := context.WithTimeout(ctx, 45*time.Second)
		raw, err := fetchKylrixVaultEnvText(callCtx, id)
		cancel()
		if err != nil {
			return loaded, fmt.Errorf("loading secret %s: %w", id, err)
		}
		kv, err := envFromVaultResponse(raw)
		if err != nil {
			return loaded, fmt.Errorf("loading secret %s: %w", id, err)
		}
		for k, v := range kv {
			if k == "" || v == "" {
				continue
			}
			if err := os.Setenv(k, v); err != nil {
				return loaded, fmt.Errorf("setting env %s: %w", k, err)
			}
			if !seenKeys[k] {
				seenKeys[k] = true
				loaded = append(loaded, k)
			}
		}
	}
	sort.Strings(loaded)
	return loaded, nil
}
