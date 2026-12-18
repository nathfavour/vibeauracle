package main

import (
	"context"
	"encoding/json"
	"fmt"
	"os"
	"strings"
	"time"

	"github.com/nathfavour/vibeauracle/mcp"
	"github.com/nathfavour/vibeauracle/sys"
	"github.com/nathfavour/vibeauracle/tooling"
	"github.com/spf13/cobra"
)

var (
	mcpAddURL     string
	mcpAddToken   string
	mcpAddHeaders []string
	mcpAddEnv     []string
	mcpAddTimeout int
	mcpCallServer string
	mcpToolsJSON  bool
)

var mcpCmd = &cobra.Command{
	Use:   "mcp",
	Short: "Model Context Protocol client and server",
	Long: `Connect to MCP servers over stdio or Streamable HTTP, expose their tools to
the agent, or serve vibeaura's own tools as an MCP server.

Configuration lives in ~/.vibeauracle/mcp.json (standard mcpServers format).
Project overrides are read from .vibeauracle/mcp.json and .mcp.json.
A built-in 'kylrix' server is included automatically when credentials exist.`,
}

var mcpListCmd = &cobra.Command{
	Use:   "list",
	Short: "List configured MCP servers",
	RunE: func(cmd *cobra.Command, args []string) error {
		cfg, err := mcp.LoadConfig()
		if err != nil {
			return err
		}
		for _, name := range cfg.Names() {
			s := cfg.Servers[name]
			state := "enabled"
			if s.Disabled {
				state = "disabled"
			}
			kind := "stdio"
			if s.IsHTTP() {
				kind = "http"
			}
			fmt.Printf("%-16s %-6s %-8s %s\n", name, kind, state, s.Endpoint())
		}
		if cfg.GlobalPath != "" {
			fmt.Fprintf(os.Stderr, "\nconfig: %s\n", cfg.GlobalPath)
		}
		return nil
	},
}

var mcpAddCmd = &cobra.Command{
	Use:   "add <name> [command] [args...]",
	Short: "Add or update an MCP server",
	Args:  cobra.MinimumNArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		name := args[0]
		cfg := mcp.ServerConfig{
			Name:           name,
			Token:          mcpAddToken,
			TimeoutSeconds: mcpAddTimeout,
		}
		if mcpAddURL != "" {
			cfg.Type = "http"
			cfg.URL = mcpAddURL
		} else {
			if len(args) < 2 {
				return fmt.Errorf("provide a command or --url for HTTP servers")
			}
			cfg.Type = "stdio"
			cfg.Command = args[1]
			cfg.Args = args[2:]
		}
		if len(mcpAddHeaders) > 0 {
			cfg.Headers = map[string]string{}
			for _, h := range mcpAddHeaders {
				k, v, ok := strings.Cut(h, "=")
				if !ok {
					return fmt.Errorf("invalid header %q (want Key=Value)", h)
				}
				cfg.Headers[k] = v
			}
		}
		if len(mcpAddEnv) > 0 {
			cfg.Env = mcp.EnvMap{}
			for _, e := range mcpAddEnv {
				k, v, ok := strings.Cut(e, "=")
				if !ok {
					return fmt.Errorf("invalid env %q (want K=V)", e)
				}
				cfg.Env[k] = v
			}
		}
		if err := mcp.SaveServer(cfg); err != nil {
			return err
		}
		fmt.Printf("saved MCP server %q\n", name)
		return nil
	},
}

var mcpRemoveCmd = &cobra.Command{
	Use:   "remove <name>",
	Short: "Remove an MCP server from the global config",
	Args:  cobra.ExactArgs(1),
	RunE: func(cmd *cobra.Command, args []string) error {
		if err := mcp.RemoveServer(args[0]); err != nil {
			return err
		}
		fmt.Printf("removed MCP server %q\n", args[0])
		return nil
	},
}

var mcpToolsCmd = &cobra.Command{
	Use:   "tools [server]",
	Short: "List tools exposed by MCP servers",
	RunE: func(cmd *cobra.Command, args []string) error {
		mgr, err := mcp.LoadManager()
		if err != nil {
			return err
		}
		defer mgr.Close()
		server := ""
		if len(args) > 0 {
			server = args[0]
		}
		ctx, cancel := context.WithTimeout(context.Background(), 60*time.Second)
		defer cancel()
		all, listErr := mgr.ListTools(ctx, server)
		for _, name := range mgr.ServerNames() {
			if server != "" && name != server {
				continue
			}
			tools, ok := all[name]
			if !ok {
				if e := mgr.Errors()[name]; e != nil {
					fmt.Fprintf(os.Stderr, "%s: %v\n", name, e)
				}
				continue
			}
			if mcpToolsJSON {
				b, _ := json.Marshal(map[string]any{name: tools})
				fmt.Println(string(b))
				continue
			}
			for _, t := range tools {
				desc := strings.SplitN(strings.TrimSpace(t.Description), "\n", 2)[0]
				fmt.Printf("%-52s %s\n", mcp.PrefixTool(name, t.Name), desc)
			}
		}
		if listErr != nil && len(all) == 0 {
			return listErr
		}
		return nil
	},
}

var mcpCallCmd = &cobra.Command{
	Use:   "call <tool> [json-args]",
	Short: "Call an MCP tool",
	Args:  cobra.RangeArgs(1, 2),
	RunE: func(cmd *cobra.Command, args []string) error {
		mgr, err := mcp.LoadManager()
		if err != nil {
			return err
		}
		defer mgr.Close()
		var raw json.RawMessage
		if len(args) == 2 {
			raw = json.RawMessage(args[1])
			if !json.Valid(raw) {
				return fmt.Errorf("arguments must be valid JSON")
			}
		}
		ctx, cancel := context.WithTimeout(context.Background(), 90*time.Second)
		defer cancel()
		ref := args[0]
		var res *mcp.CallResult
		if mcpCallServer != "" {
			tool := ref
			if i := strings.LastIndex(ref, "__"); i >= 0 {
				tool = ref[i+2:]
			}
			res, err = mgr.Call(ctx, mcpCallServer, tool, raw)
		} else {
			res, err = mgr.CallRef(ctx, ref, raw)
		}
		if err != nil {
			return err
		}
		text := res.Text()
		if text != "" {
			fmt.Println(text)
		}
		if res.IsError {
			return fmt.Errorf("tool %s reported an error", args[0])
		}
		return nil
	},
}

var mcpServeCmd = &cobra.Command{
	Use:   "serve",
	Short: "Serve vibeaura tools over MCP (stdio)",
	RunE: func(cmd *cobra.Command, args []string) error {
		reg := tooling.Setup(sys.NewLocalFS(""), sys.NewMonitor(), tooling.NewSecurityGuard())
		return mcp.ServeStdio(cmd.Context(), reg, os.Stdin, os.Stdout)
	},
}

func init() {
	mcpAddCmd.Flags().StringVar(&mcpAddURL, "url", "", "HTTP endpoint for a Streamable HTTP server")
	mcpAddCmd.Flags().StringVar(&mcpAddToken, "token", "", "Bearer token for an HTTP server")
	mcpAddCmd.Flags().StringArrayVar(&mcpAddHeaders, "header", nil, "HTTP header Key=Value (repeatable)")
	mcpAddCmd.Flags().StringArrayVar(&mcpAddEnv, "env", nil, "Environment variable K=V for a stdio server (repeatable)")
	mcpAddCmd.Flags().IntVar(&mcpAddTimeout, "timeout", 0, "Request timeout in seconds")
	mcpCallCmd.Flags().StringVar(&mcpCallServer, "server", "", "MCP server name")
	mcpToolsCmd.Flags().BoolVar(&mcpToolsJSON, "json", false, "Output JSON")

	mcpCmd.AddCommand(mcpListCmd, mcpAddCmd, mcpRemoveCmd, mcpToolsCmd, mcpCallCmd, mcpServeCmd)
	rootCmd.AddCommand(mcpCmd)
}
