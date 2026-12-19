package tooling

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
)

func TestEditFileToolUniqueReplace(t *testing.T) {
	fs := &MockFS{Files: map[string][]byte{"main.go": []byte("func Add(a, b int) int {\n\treturn a - b\n}\n")}}
	tool := NewEditFileTool(fs)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"main.go","old":"return a - b","new":"return a + b"}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Status != "success" || !strings.Contains(res.Content, "line 2") {
		t.Fatalf("result = %+v", res)
	}
	if got := string(fs.Files["main.go"]); !strings.Contains(got, "return a + b") {
		t.Fatalf("file not updated: %q", got)
	}
}

func TestEditFileToolAmbiguousAndNotAllowed(t *testing.T) {
	fs := &MockFS{Files: map[string][]byte{"a.txt": []byte("x\nx\n")}}
	tool := NewEditFileTool(fs)
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old":"x","new":"y"}`)); err == nil {
		t.Fatal("expected ambiguous match error")
	}
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old":"x","new":"y","all":true}`))
	if err != nil || res.Status != "success" {
		t.Fatalf("all replace failed: res=%+v err=%v", res, err)
	}
	if got := string(fs.Files["a.txt"]); got != "y\ny\n" {
		t.Fatalf("got %q", got)
	}
}

func TestEditFileToolNotFound(t *testing.T) {
	fs := &MockFS{Files: map[string][]byte{"a.txt": []byte("hello\n")}}
	tool := NewEditFileTool(fs)
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old":"missing","new":"x"}`)); err == nil {
		t.Fatal("expected not found error")
	}
}

func TestReadFileToolLineRange(t *testing.T) {
	fs := &MockFS{Files: map[string][]byte{"a.txt": []byte("one\ntwo\nthree\nfour\n")}}
	tool := NewReadFileTool(fs)
	res, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","start_line":2,"end_line":3}`))
	if err != nil {
		t.Fatal(err)
	}
	if res.Content != "two\nthree" {
		t.Fatalf("content = %q", res.Content)
	}
}

func TestEditFileToolRejectsNoOp(t *testing.T) {
	fs := &MockFS{Files: map[string][]byte{"a.txt": []byte("hello\n")}}
	tool := NewEditFileTool(fs)
	if _, err := tool.Execute(context.Background(), json.RawMessage(`{"path":"a.txt","old":"hello","new":"hello"}`)); err == nil {
		t.Fatal("expected no-op edit error")
	}
}
