package main

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestParseDotEnv(t *testing.T) {
	src := "# comment\nSECRET_ID=cred_123\nexport FOO='bar'\nQUOTED=\"hello world\"\nEMPTY=\nURL=https://x?a=b\n"
	got := parseDotEnv(src)
	if got["SECRET_ID"] != "cred_123" {
		t.Fatalf("SECRET_ID = %q", got["SECRET_ID"])
	}
	if got["FOO"] != "bar" || got["QUOTED"] != "hello world" {
		t.Fatalf("quoted values = %#v", got)
	}
	if got["URL"] != "https://x?a=b" {
		t.Fatalf("URL = %q", got["URL"])
	}
	if _, ok := got["EMPTY"]; !ok || got["EMPTY"] != "" {
		t.Fatalf("EMPTY = %q, ok=%v", got["EMPTY"], ok)
	}
	if len(got) != 5 {
		t.Fatalf("got %d entries: %#v", len(got), got)
	}
}

func TestLoadDotEnvFillsOnlyUnset(t *testing.T) {
	dir := t.TempDir()
	if err := os.WriteFile(filepath.Join(dir, ".env"), []byte("SECRET_ID=cred_file\nVIBEAURA_DOTENV_KEEP=fromfile\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("SECRET_ID", "")
	t.Setenv("VIBEAURA_DOTENV_KEEP", "fromenv")
	loadDotEnv(dir)
	if got := os.Getenv("SECRET_ID"); got != "cred_file" {
		t.Fatalf("SECRET_ID = %q", got)
	}
	if got := os.Getenv("VIBEAURA_DOTENV_KEEP"); got != "fromenv" {
		t.Fatalf("existing env was overridden: %q", got)
	}
}

func TestEnvFromVaultResponse(t *testing.T) {
	raw := `{"id":"cred_x","format":"env","envText":"OPENROUTER_API=abc123\nOTHER=k=v\n"}`
	env, err := envFromVaultResponse(raw)
	if err != nil {
		t.Fatal(err)
	}
	if env["OPENROUTER_API"] != "abc123" || env["OTHER"] != "k=v" {
		t.Fatalf("env = %#v", env)
	}
	if _, err := envFromVaultResponse(`{"id":"x"}`); err == nil {
		t.Fatal("expected error for missing envText")
	}
}

func TestHydrateEnvSecretsFromKylrix(t *testing.T) {
	tmp := t.TempDir()
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })

	t.Setenv("SECRET_ID", "cred_test")
	t.Setenv("SECRETS_ID", "")
	key := "VIBEAURA_SECRET_TEST_KEY"
	t.Setenv(key, "")

	orig := fetchKylrixVaultEnvText
	t.Cleanup(func() { fetchKylrixVaultEnvText = orig })
	var ids []string
	fetchKylrixVaultEnvText = func(ctx context.Context, id string) (string, error) {
		ids = append(ids, id)
		return `{"id":"cred_test","format":"env","envText":"VIBEAURA_SECRET_TEST_KEY=dynamic-value\n"}`, nil
	}

	loaded, err := hydrateEnvSecrets(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if got := os.Getenv(key); got != "dynamic-value" {
		t.Fatalf("%s = %q", key, got)
	}
	if len(ids) != 1 || ids[0] != "cred_test" {
		t.Fatalf("fetched ids = %v", ids)
	}
	if len(loaded) != 1 || loaded[0] != key {
		t.Fatalf("loaded keys = %v", loaded)
	}
}

func TestHydrateEnvSecretsNoIDIsNoop(t *testing.T) {
	tmp := t.TempDir()
	oldwd, err := os.Getwd()
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Chdir(tmp); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.Chdir(oldwd) })
	t.Setenv("SECRET_ID", "")
	t.Setenv("SECRETS_ID", "")

	orig := fetchKylrixVaultEnvText
	t.Cleanup(func() { fetchKylrixVaultEnvText = orig })
	called := false
	fetchKylrixVaultEnvText = func(ctx context.Context, id string) (string, error) {
		called = true
		return "", nil
	}

	loaded, err := hydrateEnvSecrets(context.Background())
	if err != nil || len(loaded) != 0 {
		t.Fatalf("loaded=%v err=%v", loaded, err)
	}
	if called {
		t.Fatal("vault fetch should not be called without SECRET_ID")
	}
}
