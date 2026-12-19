package tooling

import (
	"context"
	"encoding/json"
	"fmt"
	"io/fs"
	"os"
	"path/filepath"
	"regexp"
	"strings"

	"github.com/nathfavour/vibeauracle/sys"
)

// ListDirTool provides enhanced directory listing with metadata and ignoring capabilities.
type ListDirTool struct {
	fs sys.FS
}

func NewListDirTool(f sys.FS) *ListDirTool {
	return &ListDirTool{fs: f}
}

func (t *ListDirTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "fs_list_dir",
		Description: "List files in a directory with metadata (size, type).",
		Source:      "system",
		Category:    CategoryFileSystem,
		Roles:       []AgentRole{RoleCoder, RoleResearcher, RoleArchitect}, // "RoleResearch" typo fixed to "RoleResearcher" in logic
		Complexity:  2,
		Permissions: []Permission{PermRead},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Absolute path to the directory"}
			},
			"required": ["path"]
		}`),
	}
}

func (t *ListDirTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}

	files, err := t.fs.ListFiles(input.Path)
	if err != nil {
		return &ToolResult{Status: "error", Error: err}, err
	}

	return &ToolResult{
		Status:  "success",
		Content: strings.Join(files, "\n"),
		Data:    files,
	}, nil
}

// GrepTool searches for regex patterns inside files using a native walker.
type GrepTool struct{}

func (t *GrepTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "fs_grep",
		Description: "Search for regex patterns in files (pure Go, no external grep required).",
		Source:      "system",
		Category:    CategoryAnalysis,
		Roles:       []AgentRole{RoleResearcher, RoleEngineer},
		Complexity:  3,
		Permissions: []Permission{PermRead},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "File or directory to search"},
				"pattern": {"type": "string", "description": "Regex pattern"},
				"recursive": {"type": "boolean", "description": "Search subdirectories"}
			},
			"required": ["path", "pattern"]
		}`),
	}
}

func (t *GrepTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Path      string `json:"path"`
		Pattern   string `json:"pattern"`
		Recursive bool   `json:"recursive"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}
	re, err := regexp.Compile(input.Pattern)
	if err != nil {
		return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	ReportStatus("🔍", "exec", fmt.Sprintf("Searching for '%s' in %s", input.Pattern, input.Path))

	const maxMatches = 500
	var matches []string
	searchFile := func(path string) {
		raw, err := os.ReadFile(path)
		if err != nil || len(raw) > 4<<20 {
			return
		}
		if idx := strings.IndexByte(string(raw[:min(len(raw), 8192)]), 0); idx >= 0 {
			return
		}
		for i, line := range strings.Split(string(raw), "\n") {
			if re.MatchString(line) {
				if len(line) > 400 {
					line = line[:400] + "..."
				}
				matches = append(matches, fmt.Sprintf("%s:%d:%s", path, i+1, line))
				if len(matches) >= maxMatches {
					return
				}
			}
		}
	}

	info, err := os.Stat(input.Path)
	if err != nil {
		return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	if !info.IsDir() {
		searchFile(input.Path)
	} else if !input.Recursive {
		entries, _ := os.ReadDir(input.Path)
		for _, e := range entries {
			if len(matches) >= maxMatches || ctx.Err() != nil {
				break
			}
			if !e.IsDir() {
				searchFile(filepath.Join(input.Path, e.Name()))
			}
		}
	} else {
		_ = filepath.WalkDir(input.Path, func(path string, d fs.DirEntry, walkErr error) error {
			if walkErr != nil {
				return nil
			}
			if ctx.Err() != nil || len(matches) >= maxMatches {
				return filepath.SkipAll
			}
			if d.IsDir() {
				switch d.Name() {
				case ".git", "node_modules", "vendor", "target", "dist", "build", ".venv", "__pycache__":
					return filepath.SkipDir
				}
				return nil
			}
			searchFile(path)
			return nil
		})
	}

	content := "No matches found."
	if len(matches) > 0 {
		content = strings.Join(matches, "\n")
		if len(matches) >= maxMatches {
			content += fmt.Sprintf("\n... (truncated at %d matches)", maxMatches)
		}
		content, _ = truncateToolOutput(content, maxToolOutputBytes)
	}
	return &ToolResult{Status: "success", Content: content, Data: matches}, nil
}

// FileStatsTool provides detailed inode information.
type FileStatsTool struct {
	fs sys.FS
}

func NewFileStatsTool(f sys.FS) *FileStatsTool {
	return &FileStatsTool{fs: f}
}

func (t *FileStatsTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "fs_stat",
		Description: "Get detailed metadata (size, modtime, permissions) for a file.",
		Source:      "system",
		Category:    CategoryFileSystem,
		Roles:       []AgentRole{RoleQA, RoleEngineer},
		Complexity:  1,
		Permissions: []Permission{PermRead},
		Parameters: json.RawMessage(`{
			"type": "object",
			"properties": {
				"path": {"type": "string", "description": "Path to file"}
			},
			"required": ["path"]
		}`),
	}
}

func (t *FileStatsTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var input struct {
		Path string `json:"path"`
	}
	if err := json.Unmarshal(args, &input); err != nil {
		return nil, err
	}

	info, err := os.Stat(input.Path)
	if err != nil {
		return &ToolResult{Status: "error", Error: err}, err
	}

	return &ToolResult{
		Status:  "success",
		Content: fmt.Sprintf("%s: size=%d mode=%s mod=%s", info.Name(), info.Size(), info.Mode(), info.ModTime()),
		Data: map[string]interface{}{
			"name":     info.Name(),
			"size":     info.Size(),
			"mode":     info.Mode().String(),
			"mod_time": info.ModTime(),
			"is_dir":   info.IsDir(),
		},
	}, nil
}
