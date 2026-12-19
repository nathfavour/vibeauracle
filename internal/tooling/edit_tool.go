package tooling

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nathfavour/vibeauracle/sys"
)

// EditFileTool applies a minimal old/new substring replacement to an existing file.
type EditFileTool struct {
	fs sys.FS
}

func NewEditFileTool(f sys.FS) *EditFileTool {
	return &EditFileTool{fs: f}
}

func (t *EditFileTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "sys_edit",
		Description: "Replace exact unique substring in an existing file (cheapest edit).",
		Source:      "system",
		Category:    CategoryFileSystem,
		Roles:       []AgentRole{RoleCoder, RoleEngineer},
		Complexity:  4,
		Permissions: []Permission{PermWrite, PermRead},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Path to the file to edit"},
				"old": {"type": "string", "description": "Exact existing text to replace"},
				"new": {"type": "string", "description": "Replacement text"},
				"all": {"type": "boolean", "description": "Replace every occurrence"}
			},
			"required": ["path", "old", "new"]
		}`),
	}
}

func (t *EditFileTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Path string `json:"path"`
		Old  string `json:"old"`
		New  string `json:"new"`
		All  bool   `json:"all"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}
	if strings.TrimSpace(input.Path) == "" {
		return editError(fmt.Errorf("path is required"))
	}
	if input.Old == "" {
		return editError(fmt.Errorf("old text is required; use sys_write_file to create or rewrite a file"))
	}
	if input.Old == input.New {
		return editError(fmt.Errorf("old and new are identical; nothing to change"))
	}

	raw, err := t.fs.ReadFile(input.Path)
	if err != nil {
		return editError(fmt.Errorf("reading %s: %w", input.Path, err))
	}
	content := string(raw)
	oldText, newText := input.Old, input.New

	count := strings.Count(content, oldText)
	if count == 0 {
		altOld, altNew, altContent, altCount := normalizeLineEndings(content, oldText, newText)
		if altCount > 0 {
			content, oldText, newText, count = altContent, altOld, altNew, altCount
		}
	}
	if count == 0 {
		return editError(fmt.Errorf("old text not found in %s; read the file and copy the exact text", input.Path))
	}
	if count > 1 && !input.All {
		return editError(fmt.Errorf("old text matches %d times in %s (lines %s); include more context or set all=true", count, input.Path, lineNumbers(content, oldText, 5)))
	}

	linesBefore := strings.Count(content, "\n")
	var updated string
	if input.All {
		updated = strings.ReplaceAll(content, oldText, newText)
	} else {
		updated = strings.Replace(content, oldText, newText, 1)
	}
	linesAfter := strings.Count(updated, "\n")
	if err := t.fs.WriteFile(input.Path, []byte(updated)); err != nil {
		return editError(fmt.Errorf("writing %s: %w", input.Path, err))
	}

	ReportStatus("✏️", "exec", fmt.Sprintf("Edited %s", input.Path))
	delta := linesAfter - linesBefore
	summary := fmt.Sprintf("Edited %s", input.Path)
	if input.All {
		summary += fmt.Sprintf(" (%d replacements)", count)
	} else if line := lineOf(content, oldText); line > 0 {
		summary += fmt.Sprintf(" at line %d", line)
	}
	summary += fmt.Sprintf("; lines %+d", delta)
	return &ToolResult{
		Status:    "success",
		Content:   summary,
		Artifacts: []string{input.Path},
	}, nil
}

func editError(err error) (*ToolResult, error) {
	return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
}

func normalizeLineEndings(content, oldText, newText string) (string, string, string, int) {
	if strings.Contains(content, "\r\n") && !strings.Contains(oldText, "\r\n") {
		old := strings.ReplaceAll(oldText, "\n", "\r\n")
		if c := strings.Count(content, old); c > 0 {
			return old, strings.ReplaceAll(newText, "\n", "\r\n"), content, c
		}
	}
	if !strings.Contains(content, "\r\n") && strings.Contains(oldText, "\r\n") {
		old := strings.ReplaceAll(oldText, "\r\n", "\n")
		if c := strings.Count(content, old); c > 0 {
			return old, strings.ReplaceAll(newText, "\r\n", "\n"), content, c
		}
	}
	return oldText, newText, content, 0
}

func lineOf(content, sub string) int {
	idx := strings.Index(content, sub)
	if idx < 0 {
		return 0
	}
	return 1 + strings.Count(content[:idx], "\n")
}

func lineNumbers(content, sub string, limit int) string {
	var lines []string
	offset := 0
	for len(lines) < limit {
		idx := strings.Index(content[offset:], sub)
		if idx < 0 {
			break
		}
		pos := offset + idx
		lines = append(lines, fmt.Sprintf("%d", 1+strings.Count(content[:pos], "\n")))
		offset = pos + len(sub)
		if offset >= len(content) {
			break
		}
	}
	if len(lines) == 0 {
		return "unknown"
	}
	return strings.Join(lines, ", ")
}
