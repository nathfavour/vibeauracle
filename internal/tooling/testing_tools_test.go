package tooling

import (
	"context"
	"os"
	"path/filepath"
	"testing"
)

func TestDetectRunnerPicksClosestMarker(t *testing.T) {
	root := t.TempDir()
	write := func(rel string) {
		p := filepath.Join(root, rel)
		if err := os.MkdirAll(filepath.Dir(p), 0o755); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(p, []byte("x"), 0o644); err != nil {
			t.Fatal(err)
		}
	}
	write("go.mod")
	write("Cargo.toml")
	write("web/package.json")
	write("crate/Cargo.toml")
	write("pkg/go.mod")

	tt := &TesterTool{}
	ctx := context.Background()

	_, dir, args, err := tt.detectRunner(ctx, filepath.Join(root, "crate"))
	if err != nil {
		t.Fatal(err)
	}
	if filepath.Base(dir) != "crate" {
		t.Errorf("crate dir = %s", dir)
	}
	if len(args) != 1 || args[0] != "test" {
		t.Errorf("crate args = %v", args)
	}

	// package.json at web should beat root go.mod even if npm is installed.
	_, dir, _, err = tt.detectRunner(ctx, filepath.Join(root, "web"))
	if err != nil {
		t.Skipf("npm not installed: %v", err)
	}
	if filepath.Base(dir) != "web" {
		t.Errorf("web dir = %s", dir)
	}

	// No marker anywhere should error rather than guessing.
	if _, _, _, err := tt.detectRunner(ctx, t.TempDir()); err == nil {
		t.Error("expected error for markerless directory")
	}
}
