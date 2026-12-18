package lang

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestDetect(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "go.mod"), "module x\n")
	mustWrite(t, filepath.Join(dir, "main.go"), "package main\nfunc main() {}\n")
	mustWrite(t, filepath.Join(dir, "web", "app.ts"), "export function hello(x: string): string { return x }\n")
	mustWrite(t, filepath.Join(dir, "crate", "Cargo.toml"), "[package]\nname = \"crate\"\n")
	mustWrite(t, filepath.Join(dir, "crate", "src", "lib.rs"), "pub fn add(a: i32, b: i32) -> i32 { a + b }\n")
	info, err := Detect(dir)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]LanguageInfo{}
	for _, l := range info.Languages {
		got[l.Language] = l
	}
	if got["go"].Files != 1 || got["typescript"].Files != 1 || got["rust"].Files != 1 {
		t.Fatalf("unexpected languages: %+v", info.Languages)
	}
	if len(got["go"].Markers) != 1 || got["go"].Markers[0] != "go.mod" {
		t.Fatalf("missing go marker: %+v", got["go"])
	}
}

func TestOutlineGo(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "a.go")
	mustWrite(t, path, `package demo

import "fmt"

type Thing struct{ Name string }

type Runner interface{ Run() error }

const Version = "1"

func New() *Thing { fmt.Println(); return &Thing{} }

func (t *Thing) Run() error { return nil }
`)
	o, err := OutlineFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", o.Errors)
	}
	if o.Package != "demo" {
		t.Fatalf("package = %q", o.Package)
	}
	kinds := map[string]string{}
	for _, s := range o.Symbols {
		kinds[s.Name] = s.Kind
	}
	for name, want := range map[string]string{
		"Thing": "struct", "Runner": "interface", "Version": "const", "New": "function", "Run": "method",
	} {
		if kinds[name] != want {
			t.Errorf("symbol %s kind = %q, want %q", name, kinds[name], want)
		}
	}
	if len(o.Imports) != 1 || o.Imports[0] != "fmt" {
		t.Errorf("imports = %v", o.Imports)
	}
}

func TestOutlineTypeScript(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "app.ts")
	mustWrite(t, path, `import { x } from "./dep";

export interface User { id: string }

export type ID = string;

export class Service {
  private count = 0;
  async load(id: string): Promise<User> {
    return { id };
  }
}

export const handler = async (req: string): Promise<void> => {
  if (req) { console.log("ok"); }
};

function helper(a: number, b: number): number { return a + b; }
`)
	o, err := OutlineFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(o.Errors) > 0 {
		t.Fatalf("unexpected errors: %v", o.Errors)
	}
	got := map[string]Symbol{}
	for _, s := range o.Symbols {
		got[s.Name] = s
	}
	checks := map[string]string{
		"User": "interface", "ID": "type", "Service": "class", "load": "method",
		"handler": "function", "helper": "function",
	}
	for name, want := range checks {
		s, ok := got[name]
		if !ok {
			t.Errorf("missing symbol %s in %+v", name, o.Symbols)
			continue
		}
		if s.Kind != want {
			t.Errorf("symbol %s kind = %q, want %q", name, s.Kind, want)
		}
	}
	if got["load"].Receiver != "Service" {
		t.Errorf("load receiver = %q", got["load"].Receiver)
	}
	if len(o.Imports) != 1 || o.Imports[0] != "./dep" {
		t.Errorf("imports = %v", o.Imports)
	}
}

func TestOutlineRust(t *testing.T) {
	dir := t.TempDir()
	path := filepath.Join(dir, "lib.rs")
	mustWrite(t, path, `use std::fmt;

pub struct Client { url: String }

pub enum Mode { Fast, Slow }

pub trait Connect { fn connect(&self); }

impl Client {
    pub async fn fetch(&self, path: &str) -> Result<String, String> {
        let quote = '"';
        Ok(format!("{} {}", path, quote))
    }
}

pub fn make() -> Client { Client { url: String::new() } }
`)
	o, err := OutlineFile(path)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]Symbol{}
	for _, s := range o.Symbols {
		got[s.Kind+":"+s.Name] = s
	}
	for _, key := range []string{"struct:Client", "enum:Mode", "trait:Connect", "method:fetch", "function:make"} {
		if _, ok := got[key]; !ok {
			t.Errorf("missing symbol %s in %+v", key, o.Symbols)
		}
	}
	if got["method:fetch"].Receiver != "Client" {
		t.Errorf("fetch receiver = %q", got["method:fetch"].Receiver)
	}
}

func TestCheck(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "ok.go"), "package ok\nfunc F() int { return 1 }\n")
	diags, err := Check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) != 0 {
		t.Fatalf("expected clean, got %+v", diags)
	}
	mustWrite(t, filepath.Join(dir, "bad.go"), "package bad\nfunc G( {\n")
	mustWrite(t, filepath.Join(dir, "bad.ts"), "export function f() { return (1 }\n")
	diags, err = Check(dir)
	if err != nil {
		t.Fatal(err)
	}
	if len(diags) < 2 {
		t.Fatalf("expected syntax diagnostics, got %+v", diags)
	}
	foundTS := false
	for _, d := range diags {
		if strings.HasSuffix(d.File, "bad.ts") {
			foundTS = true
		}
	}
	if !foundTS {
		t.Fatalf("missing ts diagnostic: %+v", diags)
	}
}

func TestIndex(t *testing.T) {
	dir := t.TempDir()
	mustWrite(t, filepath.Join(dir, "a.go"), "package a\nfunc Alpha() {}\n")
	mustWrite(t, filepath.Join(dir, "b.rs"), "pub fn beta() {}\n")
	entries, err := Index(dir)
	if err != nil {
		t.Fatal(err)
	}
	names := []string{}
	for _, e := range entries {
		names = append(names, e.Name)
	}
	if len(names) != 2 || names[0] != "Alpha" || names[1] != "beta" {
		t.Fatalf("entries = %+v", entries)
	}
}

func mustWrite(t *testing.T, path, content string) {
	t.Helper()
	if err := os.MkdirAll(filepath.Dir(path), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(path, []byte(content), 0o644); err != nil {
		t.Fatal(err)
	}
}
