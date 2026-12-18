package mcp

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"os"

	"github.com/nathfavour/vibeauracle/tooling"
)

// ServeStdio runs vibeaura as an MCP server over stdin/stdout, exposing the
// tool registry to any MCP client (including other agents).
func ServeStdio(ctx context.Context, registry *tooling.Registry, in io.Reader, out io.Writer) error {
	if in == nil {
		in = os.Stdin
	}
	if out == nil {
		out = os.Stdout
	}
	reader := bufio.NewReaderSize(in, 1<<20)
	enc := json.NewEncoder(out)

	for {
		select {
		case <-ctx.Done():
			return nil
		default:
		}
		line, err := reader.ReadBytes('\n')
		if err != nil {
			if err == io.EOF {
				return nil
			}
			return err
		}
		line = trimSpace(line)
		if len(line) == 0 {
			continue
		}
		var req struct {
			JSONRPC string          `json:"jsonrpc"`
			ID      json.RawMessage `json:"id"`
			Method  string          `json:"method"`
			Params  json.RawMessage `json:"params"`
		}
		if err := json.Unmarshal(line, &req); err != nil {
			continue
		}
		if len(req.ID) == 0 {
			continue // notification
		}
		resp := map[string]any{"jsonrpc": "2.0", "id": req.ID}
		switch req.Method {
		case "initialize":
			resp["result"] = map[string]any{
				"protocolVersion": ProtocolVersion,
				"capabilities":    map[string]any{"tools": map[string]any{}},
				"serverInfo": map[string]any{
					"name":    ClientName,
					"version": ClientVersion,
				},
			}
		case "ping":
			resp["result"] = map[string]any{}
		case "tools/list":
			var tools []tooling.MCPTool
			for _, t := range registry.List() {
				meta := t.Metadata()
				if meta.Deferred || meta.Source == "mcp" {
					continue
				}
				tools = append(tools, tooling.ToMCP(t))
			}
			sortMCPTools(tools)
			resp["result"] = map[string]any{"tools": tools}
		case "tools/call":
			var params struct {
				Name      string          `json:"name"`
				Arguments json.RawMessage `json:"arguments"`
			}
			if err := json.Unmarshal(req.Params, &params); err != nil {
				resp["error"] = map[string]any{"code": -32602, "message": err.Error()}
			} else if t, ok := registry.Get(params.Name); !ok {
				resp["error"] = map[string]any{"code": -32602, "message": fmt.Sprintf("unknown tool: %s", params.Name)}
			} else {
				res, err := t.Execute(ctx, params.Arguments)
				if err != nil {
					resp["result"] = map[string]any{
						"content": []map[string]any{{"type": "text", "text": err.Error()}},
						"isError": true,
					}
				} else {
					text := res.Content
					if text == "" && res.Error != nil {
						text = res.Error.Error()
					}
					resp["result"] = map[string]any{
						"content": []map[string]any{{"type": "text", "text": text}},
						"isError": res.Status == "error",
					}
				}
			}
		default:
			resp["error"] = map[string]any{"code": -32601, "message": "method not found: " + req.Method}
		}
		if err := enc.Encode(resp); err != nil {
			return err
		}
	}
}

func trimSpace(b []byte) []byte {
	start, end := 0, len(b)
	for start < end && (b[start] == ' ' || b[start] == '\t' || b[start] == '\r' || b[start] == '\n') {
		start++
	}
	for end > start && (b[end-1] == ' ' || b[end-1] == '\t' || b[end-1] == '\r' || b[end-1] == '\n') {
		end--
	}
	return b[start:end]
}

func sortMCPTools(tools []tooling.MCPTool) {
	for i := 1; i < len(tools); i++ {
		for j := i; j > 0 && tools[j].Name < tools[j-1].Name; j-- {
			tools[j], tools[j-1] = tools[j-1], tools[j]
		}
	}
}
