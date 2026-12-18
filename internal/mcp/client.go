package mcp

import (
	"context"
	"encoding/json"
	"fmt"
	"sync"
)

// Client is a connected MCP client session.
type Client struct {
	cfg         ServerConfig
	transport   transport
	mu          sync.Mutex
	id          int
	initialized bool
	server      ServerInfo
	protocol    string
	closed      bool
}

func NewClient(cfg ServerConfig) *Client {
	return &Client{cfg: cfg}
}

func (c *Client) connect(ctx context.Context) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.connectLocked(ctx)
}

func (c *Client) connectLocked(ctx context.Context) error {
	if c.initialized {
		return nil
	}
	if c.closed {
		return fmt.Errorf("mcp client %s is closed", c.cfg.Name)
	}
	if c.cfg.IsHTTP() {
		c.transport = newHTTPTransport(c.cfg)
	} else {
		st := newStdioTransport(c.cfg)
		if err := st.start(); err != nil {
			return err
		}
		c.transport = st
	}

	params := map[string]any{
		"protocolVersion": ProtocolVersion,
		"capabilities":    map[string]any{},
		"clientInfo": map[string]any{
			"name":    ClientName,
			"version": ClientVersion,
		},
	}
	res := &InitializeResult{}
	if err := c.rpcLocked(ctx, "initialize", params, res); err != nil {
		_ = c.transport.close()
		return fmt.Errorf("initialize %s: %w", c.cfg.Name, err)
	}
	if res.ProtocolVersion != "" {
		c.protocol = res.ProtocolVersion
		if ht, ok := c.transport.(*httpTransport); ok {
			ht.protocol = res.ProtocolVersion
		}
	}
	c.server = res.ServerInfo

	// The initialized notification is required for Streamable HTTP servers that
	// bind sessions; some stateless servers return 202/204 and ignore it.
	if err := c.notifyLocked(ctx, "notifications/initialized", nil); err != nil {
		_ = c.transport.close()
		return fmt.Errorf("initialized notification %s: %w", c.cfg.Name, err)
	}
	c.initialized = true
	return nil
}

func (c *Client) ServerInfo() ServerInfo {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.server
}

func (c *Client) ListTools(ctx context.Context) ([]Tool, error) {
	c.mu.Lock()
	if err := c.connectLocked(ctx); err != nil {
		c.mu.Unlock()
		return nil, err
	}
	c.mu.Unlock()

	var all []Tool
	cursor := ""
	for {
		params := map[string]any{}
		if cursor != "" {
			params["cursor"] = cursor
		}
		var res struct {
			Tools      []Tool `json:"tools"`
			NextCursor string `json:"nextCursor"`
		}
		c.mu.Lock()
		err := c.rpcLocked(ctx, "tools/list", params, &res)
		c.mu.Unlock()
		if err != nil {
			return nil, err
		}
		all = append(all, res.Tools...)
		if res.NextCursor == "" {
			break
		}
		cursor = res.NextCursor
	}
	return all, nil
}

func (c *Client) CallTool(ctx context.Context, name string, args json.RawMessage) (*CallResult, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := c.connectLocked(ctx); err != nil {
		return nil, err
	}
	var arguments any = map[string]any{}
	if len(args) > 0 {
		if err := json.Unmarshal(args, &arguments); err != nil {
			return nil, fmt.Errorf("invalid arguments for %s: %w", name, err)
		}
	}
	var res CallResult
	if err := c.rpcLocked(ctx, "tools/call", map[string]any{
		"name":      name,
		"arguments": arguments,
	}, &res); err != nil {
		return nil, err
	}
	return &res, nil
}

func (c *Client) Close() error {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.closed = true
	if c.transport != nil {
		return c.transport.close()
	}
	return nil
}

func (c *Client) rpcLocked(ctx context.Context, method string, params any, out any) error {
	c.id++
	payload, err := json.Marshal(map[string]any{
		"jsonrpc": "2.0",
		"id":      c.id,
		"method":  method,
		"params":  params,
	})
	if err != nil {
		return err
	}
	raw, err := c.transport.request(ctx, payload, false)
	if err != nil {
		return err
	}
	var resp rpcResponse
	if err := json.Unmarshal(raw, &resp); err != nil {
		return fmt.Errorf("decode response for %s: %w", method, err)
	}
	if resp.Error != nil {
		return resp.Error
	}
	if out == nil || len(resp.Result) == 0 {
		return nil
	}
	if err := json.Unmarshal(resp.Result, out); err != nil {
		return fmt.Errorf("decode result for %s: %w", method, err)
	}
	return nil
}

func (c *Client) notifyLocked(ctx context.Context, method string, params any) error {
	msg := map[string]any{
		"jsonrpc": "2.0",
		"method":  method,
	}
	if params != nil {
		msg["params"] = params
	}
	payload, err := json.Marshal(msg)
	if err != nil {
		return err
	}
	_, err = c.transport.request(ctx, payload, true)
	return err
}
