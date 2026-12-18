package tooling

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
)

// TesterTool autonomously runs tests for the project.
type TesterTool struct{}

func (t *TesterTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "tester",
		Description: "Autonomously detect and run tests for the current project. Supports Go, Node.js, Python, and Rust.",
		Source:      "system",
		Category:    CategoryDevOps,
		Roles:       []AgentRole{RoleEngineer, RoleCoder},
		Complexity:  5,
		Permissions: []Permission{PermExecute, PermRead},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Specific path or package to test. Defaults to current directory."},
				"args": {"type": "array", "items": {"type": "string"}, "description": "Extra arguments to pass to the test runner (e.g. ['-v', '-run', 'TestName'])."}
			}
		}`),
	}
}

func (t *TesterTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Path string   `json:"path"`
		Args []string `json:"args"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}

	// 1. Detect project type and runner from ecosystem markers
	runner, runDir, cmdArgs, err := t.detectRunner(ctx, input.Path)
	if err != nil {
		return &ToolResult{Status: "error", Content: fmt.Sprintf("Failed to detect test runner: %v", err), Error: err}, nil
	}

	// 2. Append extra args
	if len(input.Args) > 0 {
		cmdArgs = append(cmdArgs, input.Args...)
	}

	ReportStatus("🧪", "testing", fmt.Sprintf("Running: %s %s", runner, strings.Join(cmdArgs, " ")))

	// 3. Execute
	cmd := exec.CommandContext(ctx, runner, cmdArgs...)
	cmd.Dir = runDir
	out, err := cmd.CombinedOutput()

	status := "success"
	if err != nil {
		status = "failure"
	}

	return &ToolResult{
		Status:  status,
		Content: string(out),
		Error:   err,
	}, nil
}

func (t *TesterTool) detectRunner(ctx context.Context, path string) (string, string, []string, error) {
	start := path
	if start == "" {
		start = "."
	}
	abs, err := filepath.Abs(start)
	if err != nil {
		abs = start
	}
	if info, err := os.Stat(abs); err == nil && !info.IsDir() {
		abs = filepath.Dir(abs)
	}

	// Walk up to the nearest directory with a project marker; the closest
	// marker wins so nested TS/Rust packages are not shadowed by a root go.mod.
	dir := abs
	for {
		if hasAny(dir, "go.mod", "go.work") {
			runner, err := look("go")
			if err != nil {
				return "", "", nil, err
			}
			return runner, abs, []string{"test", "./..."}, nil
		}
		if hasAny(dir, "Cargo.toml") {
			runner, err := look("cargo")
			if err != nil {
				return "", "", nil, err
			}
			return runner, dir, []string{"test"}, nil
		}
		if hasAny(dir, "package.json") {
			runner, err := look("npm")
			if err != nil {
				return "", "", nil, err
			}
			return runner, dir, []string{"test"}, nil
		}
		if hasAny(dir, "pyproject.toml", "requirements.txt", "setup.py", "pytest.ini") {
			if runner, err := look("pytest"); err == nil {
				return runner, dir, []string{}, nil
			}
			if runner, err := look("python3"); err == nil {
				return runner, dir, []string{"-m", "unittest", "discover"}, nil
			}
			runner, err := look("python")
			if err != nil {
				return "", "", nil, err
			}
			return runner, dir, []string{"-m", "unittest", "discover"}, nil
		}
		parent := filepath.Dir(dir)
		if parent == dir {
			break
		}
		dir = parent
	}
	return "", "", nil, fmt.Errorf("no go.mod, Cargo.toml, package.json or Python project marker found from %s", start)
}

func hasAny(dir string, names ...string) bool {
	for _, n := range names {
		if _, err := os.Stat(filepath.Join(dir, n)); err == nil {
			return true
		}
	}
	return false
}

func look(bin string) (string, error) {
	p, err := exec.LookPath(bin)
	if err != nil {
		return "", fmt.Errorf("%s not found in PATH", bin)
	}
	return p, nil
}
