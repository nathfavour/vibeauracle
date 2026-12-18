package tooling

import (
	"context"
	"encoding/json"
	"fmt"
	"strings"

	"github.com/nathfavour/vibeauracle/tooling/lang"
)

func langParamSchema(props string, required ...string) json.RawMessage {
	req := ""
	if len(required) > 0 {
		parts := make([]string, len(required))
		for i, r := range required {
			parts[i] = `"` + r + `"`
		}
		req = `,"required":[` + strings.Join(parts, ",") + `]`
	}
	return json.RawMessage(`{"type":"object","properties":{` + props + `}` + req + `}`)
}

var langPathProp = `"path":{"type":"string","description":"File or directory (default: current directory)"}`

type LangOutlineTool struct{}

func (t *LangOutlineTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "lang_outline",
		Description: "Offline structural outline (functions, methods, types, classes, traits) for Go, TypeScript, JavaScript and Rust files or directories.",
		Source:      "system",
		Category:    CategoryAnalysis,
		Roles:       []AgentRole{RoleCoder, RoleEngineer, RoleArchitect, RoleResearcher},
		Complexity:  3,
		Permissions: []Permission{PermRead},
		Parameters:  langParamSchema(langPathProp + `,"limit":{"type":"integer","description":"Max symbols to return (default 150)"}`),
	}
}

func (t *LangOutlineTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var in struct {
		Path  string `json:"path"`
		Limit int    `json:"limit"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if in.Path == "" {
		in.Path = "."
	}
	if in.Limit <= 0 {
		in.Limit = 150
	}
	var outlines []lang.FileOutline
	if strings.HasSuffix(in.Path, ".go") || strings.HasSuffix(in.Path, ".ts") || strings.HasSuffix(in.Path, ".tsx") ||
		strings.HasSuffix(in.Path, ".js") || strings.HasSuffix(in.Path, ".jsx") || strings.HasSuffix(in.Path, ".rs") {
		o, err := lang.OutlineFile(in.Path)
		if err != nil {
			return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
		}
		outlines = []lang.FileOutline{o}
	} else {
		all, err := lang.OutlineDir(in.Path)
		if err != nil {
			return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
		}
		outlines = all
	}
	var sb strings.Builder
	total := 0
	truncated := false
	for _, o := range outlines {
		if total >= in.Limit {
			truncated = true
			break
		}
		headerWritten := false
		for _, s := range o.Symbols {
			if total >= in.Limit {
				truncated = true
				break
			}
			if !headerWritten {
				sb.WriteString(fmt.Sprintf("# %s (%s", o.File, o.Lang))
				if o.Package != "" {
					sb.WriteString(", package " + o.Package)
				}
				sb.WriteString(")\n")
				headerWritten = true
			}
			total++
			sb.WriteString(fmt.Sprintf("%d %s %s", s.Line, s.Kind, s.Name))
			if s.Receiver != "" {
				sb.WriteString(" [" + s.Receiver + "]")
			}
			if s.Signature != "" {
				sb.WriteString(" — " + s.Signature)
			}
			sb.WriteString("\n")
		}
		for _, e := range o.Errors {
			sb.WriteString("! " + e + "\n")
		}
	}
	if total == 0 {
		sb.WriteString("No symbols found.")
	}
	if truncated {
		sb.WriteString(fmt.Sprintf("... truncated at %d symbols; pass limit or narrow path", in.Limit))
	}
	return &ToolResult{Status: "success", Content: strings.TrimSpace(sb.String()), Data: outlines}, nil
}

type LangIndexTool struct{}

func (t *LangIndexTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "lang_index",
		Description: "Build an offline symbol index across Go, TypeScript, JavaScript and Rust sources; optionally filter by name substring.",
		Source:      "system",
		Category:    CategoryAnalysis,
		Roles:       []AgentRole{RoleCoder, RoleEngineer, RoleArchitect, RoleResearcher},
		Complexity:  3,
		Permissions: []Permission{PermRead},
		Parameters:  langParamSchema(langPathProp + `,"query":{"type":"string","description":"Optional name filter"},"limit":{"type":"integer","description":"Max results (default 200)"}`),
	}
}

func (t *LangIndexTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var in struct {
		Path  string `json:"path"`
		Query string `json:"query"`
		Limit int    `json:"limit"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if in.Path == "" {
		in.Path = "."
	}
	if in.Limit <= 0 {
		in.Limit = 200
	}
	entries, err := lang.Index(in.Path)
	if err != nil {
		return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	q := strings.ToLower(strings.TrimSpace(in.Query))
	var sb strings.Builder
	shown := 0
	for _, e := range entries {
		if q != "" && !strings.Contains(strings.ToLower(e.Name), q) {
			continue
		}
		if shown >= in.Limit {
			break
		}
		shown++
		sb.WriteString(fmt.Sprintf("%s:%d %s %s", e.File, e.Line, e.Kind, e.Name))
		if e.Signature != "" && e.Kind != "const" && e.Kind != "var" && e.Kind != "let" {
			sb.WriteString(" — " + e.Signature)
		}
		sb.WriteString("\n")
	}
	if shown == 0 {
		sb.WriteString("No matching symbols.")
	}
	return &ToolResult{Status: "success", Content: strings.TrimSpace(sb.String()), Data: entries}, nil
}

type LangCheckTool struct{}

func (t *LangCheckTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "lang_check",
		Description: "Run offline syntax diagnostics (Go parser + delimiter checks) for Go, TypeScript, JavaScript and Rust sources.",
		Source:      "system",
		Category:    CategoryAnalysis,
		Roles:       []AgentRole{RoleCoder, RoleEngineer, RoleQA},
		Complexity:  3,
		Permissions: []Permission{PermRead},
		Parameters:  langParamSchema(langPathProp),
	}
}

func (t *LangCheckTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var in struct {
		Path string `json:"path"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if in.Path == "" {
		in.Path = "."
	}
	diags, err := lang.Check(in.Path)
	if err != nil {
		return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	if len(diags) == 0 {
		return &ToolResult{Status: "success", Content: "No issues found.", Data: diags}, nil
	}
	var sb strings.Builder
	for _, d := range diags {
		pos := d.File
		if d.Line > 0 {
			pos += fmt.Sprintf(":%d", d.Line)
			if d.Column > 0 {
				pos += fmt.Sprintf(":%d", d.Column)
			}
		}
		sb.WriteString(fmt.Sprintf("%s: %s: %s\n", pos, d.Severity, d.Message))
	}
	return &ToolResult{Status: "success", Content: strings.TrimSpace(sb.String()), Data: diags}, nil
}

type LangDetectTool struct{}

func (t *LangDetectTool) Metadata() ToolMetadata {
	return ToolMetadata{
		Name:        "lang_detect",
		Description: "Detect project languages, file counts and ecosystem markers (go.mod, package.json, Cargo.toml) offline.",
		Source:      "system",
		Category:    CategoryAnalysis,
		Roles:       []AgentRole{RoleCoder, RoleEngineer, RoleArchitect},
		Complexity:  2,
		Permissions: []Permission{PermRead},
		Parameters:  langParamSchema(langPathProp),
	}
}

func (t *LangDetectTool) Execute(ctx context.Context, args json.RawMessage) (*ToolResult, error) {
	var in struct {
		Path string `json:"path"`
	}
	if len(args) > 0 {
		_ = json.Unmarshal(args, &in)
	}
	if in.Path == "" {
		in.Path = "."
	}
	info, err := lang.Detect(in.Path)
	if err != nil {
		return &ToolResult{Status: "error", Content: err.Error(), Error: err}, err
	}
	var sb strings.Builder
	sb.WriteString("root: " + info.Root + "\n")
	for _, l := range info.Languages {
		sb.WriteString(fmt.Sprintf("- %s: %d files", l.Language, l.Files))
		if len(l.Markers) > 0 {
			sb.WriteString(" (" + strings.Join(l.Markers, ", ") + ")")
		}
		sb.WriteString("\n")
	}
	if len(info.Languages) == 0 {
		sb.WriteString("No Go, TypeScript or Rust sources detected.")
	}
	return &ToolResult{Status: "success", Content: strings.TrimSpace(sb.String()), Data: info}, nil
}
