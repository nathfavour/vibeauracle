package mcp

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"sync"
	"time"
)

// transport sends JSON-RPC payloads. It returns the raw response body for a
// request, or nil for a notification.
type transport interface {
	request(ctx context.Context, payload []byte, notification bool) ([]byte, error)
	close() error
}

// stdioTransport speaks newline-delimited JSON-RPC over a child process.
type stdioTransport struct {
	cmd    *exec.Cmd
	stdin  io.WriteCloser
	reader *bufio.Reader
	mu     sync.Mutex
	closed bool
	stderr *ringBuffer
}

type ringBuffer struct {
	mu  sync.Mutex
	buf []byte
	max int
}

func newRingBuffer(max int) *ringBuffer {
	return &ringBuffer{max: max}
}

func (r *ringBuffer) Write(p []byte) (int, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	r.buf = append(r.buf, p...)
	if len(r.buf) > r.max {
		r.buf = r.buf[len(r.buf)-r.max:]
	}
	return len(p), nil
}

func (r *ringBuffer) String() string {
	r.mu.Lock()
	defer r.mu.Unlock()
	return strings.TrimSpace(string(r.buf))
}

func newStdioTransport(cfg ServerConfig) *stdioTransport {
	cmd := exec.Command(cfg.Command, cfg.Args...)
	cmd.Env = os.Environ()
	for k, v := range cfg.ResolvedEnv() {
		cmd.Env = append(cmd.Env, k+"="+v)
	}
	t := &stdioTransport{cmd: cmd, stderr: newRingBuffer(8192)}
	cmd.Stderr = t.stderr
	return t
}

func (t *stdioTransport) start() error {
	stdin, err := t.cmd.StdinPipe()
	if err != nil {
		return fmt.Errorf("mcp stdio stdin: %w", err)
	}
	stdout, err := t.cmd.StdoutPipe()
	if err != nil {
		return fmt.Errorf("mcp stdio stdout: %w", err)
	}
	if err := t.cmd.Start(); err != nil {
		return fmt.Errorf("mcp stdio start %q: %w", t.cmd.Path, err)
	}
	t.stdin = stdin
	t.reader = bufio.NewReaderSize(stdout, 1<<20)
	return nil
}

func (t *stdioTransport) request(ctx context.Context, payload []byte, notification bool) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil, errors.New("mcp stdio transport closed")
	}
	if t.stdin == nil {
		if err := t.start(); err != nil {
			return nil, err
		}
	}

	deadline := time.Now().Add(2 * time.Minute)
	if d, ok := ctx.Deadline(); ok && d.Before(deadline) {
		deadline = d
	}
	_ = t.cmd.Process // ensure started

	if _, err := t.stdin.Write(append(bytes.TrimSpace(payload), '\n')); err != nil {
		return nil, fmt.Errorf("mcp stdio write: %w (stderr: %s)", err, t.stderr.String())
	}
	if notification {
		return nil, nil
	}

	var reqID string
	var probe struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(payload, &probe); err == nil {
		reqID = strings.TrimSpace(string(probe.ID))
	}

	type readResult struct {
		data []byte
		err  error
	}
	ch := make(chan readResult, 1)
	go func() {
		for {
			line, err := t.reader.ReadBytes('\n')
			if err != nil {
				ch <- readResult{err: err}
				return
			}
			line = bytes.TrimSpace(line)
			if len(line) == 0 {
				continue
			}
			var msg struct {
				ID     json.RawMessage `json:"id"`
				Result json.RawMessage `json:"result"`
				Error  *rpcError       `json:"error"`
			}
			if err := json.Unmarshal(line, &msg); err != nil {
				continue
			}
			if len(msg.ID) == 0 {
				continue // server notification
			}
			if reqID != "" && strings.TrimSpace(string(msg.ID)) != reqID {
				continue
			}
			ch <- readResult{data: line}
			return
		}
	}()

	select {
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-time.After(time.Until(deadline)):
		return nil, fmt.Errorf("mcp stdio timeout waiting for response (stderr: %s)", t.stderr.String())
	case res := <-ch:
		if res.err != nil {
			return nil, fmt.Errorf("mcp stdio read: %w (stderr: %s)", res.err, t.stderr.String())
		}
		return res.data, nil
	}
}

func (t *stdioTransport) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	if t.closed {
		return nil
	}
	t.closed = true
	if t.stdin != nil {
		_ = t.stdin.Close()
	}
	if t.cmd != nil && t.cmd.Process != nil {
		_ = t.cmd.Process.Kill()
		_, _ = t.cmd.Process.Wait()
	}
	return nil
}

// httpTransport speaks the MCP Streamable HTTP transport.
type httpTransport struct {
	url       string
	headers   map[string]string
	client    *http.Client
	mu        sync.Mutex
	sessionID string
	protocol  string
}

func newHTTPTransport(cfg ServerConfig) *httpTransport {
	timeout := 60 * time.Second
	if cfg.TimeoutSeconds > 0 {
		timeout = time.Duration(cfg.TimeoutSeconds) * time.Second
	}
	headers := map[string]string{
		"User-Agent": "vibeaura-mcp/0.2",
	}
	for k, v := range cfg.ResolvedHeaders() {
		headers[k] = v
	}
	return &httpTransport{
		url:     cfg.URL,
		headers: headers,
		client:  &http.Client{Timeout: timeout},
	}
}

func (t *httpTransport) request(ctx context.Context, payload []byte, notification bool) ([]byte, error) {
	t.mu.Lock()
	defer t.mu.Unlock()

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, t.url, bytes.NewReader(payload))
	if err != nil {
		return nil, err
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	for k, v := range t.headers {
		req.Header.Set(k, v)
	}
	if t.sessionID != "" {
		req.Header.Set("Mcp-Session-Id", t.sessionID)
	}
	if t.protocol != "" {
		req.Header.Set("MCP-Protocol-Version", t.protocol)
	}

	resp, err := t.client.Do(req)
	if err != nil {
		return nil, fmt.Errorf("mcp http %s: %w", t.url, err)
	}
	defer resp.Body.Close()

	if sid := resp.Header.Get("Mcp-Session-Id"); sid != "" {
		t.sessionID = sid
	}

	if resp.StatusCode == http.StatusAccepted || resp.StatusCode == http.StatusNoContent ||
		resp.StatusCode == http.StatusOK && notification {
		_, _ = io.Copy(io.Discard, resp.Body)
		return nil, nil
	}

	if resp.StatusCode >= 400 {
		body, _ := io.ReadAll(io.LimitReader(resp.Body, 4096))
		authz := resp.Header.Get("WWW-Authenticate")
		msg := strings.TrimSpace(string(body))
		if authz != "" {
			msg = fmt.Sprintf("%s (WWW-Authenticate: %s)", msg, authz)
		}
		return nil, fmt.Errorf("mcp http status %d: %s", resp.StatusCode, msg)
	}

	ctype := strings.ToLower(resp.Header.Get("Content-Type"))
	if strings.Contains(ctype, "text/event-stream") {
		return readSSEResponse(resp.Body, payload)
	}

	body, err := io.ReadAll(io.LimitReader(resp.Body, 64<<20))
	if err != nil {
		return nil, fmt.Errorf("mcp http read: %w", err)
	}
	body = bytes.TrimSpace(body)
	if len(body) == 0 {
		return nil, nil
	}
	return body, nil
}

func readSSEResponse(r io.Reader, payload []byte) ([]byte, error) {
	var reqID string
	var probe struct {
		ID json.RawMessage `json:"id"`
	}
	if err := json.Unmarshal(payload, &probe); err == nil {
		reqID = strings.TrimSpace(string(probe.ID))
	}

	scanner := bufio.NewScanner(r)
	scanner.Buffer(make([]byte, 64*1024), 16<<20)
	var data []byte
	flush := func() ([]byte, bool) {
		if len(data) == 0 {
			return nil, false
		}
		msg := bytes.TrimSpace(data)
		data = nil
		if len(msg) == 0 {
			return nil, false
		}
		if reqID == "" {
			return msg, true
		}
		var m struct {
			ID json.RawMessage `json:"id"`
		}
		if json.Unmarshal(msg, &m) == nil && strings.TrimSpace(string(m.ID)) == reqID {
			return msg, true
		}
		return nil, false
	}
	for scanner.Scan() {
		line := scanner.Text()
		if line == "" {
			if msg, ok := flush(); ok {
				return msg, nil
			}
			continue
		}
		if strings.HasPrefix(line, "data:") {
			part := strings.TrimPrefix(line, "data:")
			part = strings.TrimPrefix(part, " ")
			if len(data) > 0 {
				data = append(data, '\n')
			}
			data = append(data, part...)
		}
	}
	if err := scanner.Err(); err != nil {
		return nil, fmt.Errorf("mcp sse read: %w", err)
	}
	if msg, ok := flush(); ok {
		return msg, nil
	}
	return nil, errors.New("mcp sse stream ended without a matching response")
}

func (t *httpTransport) close() error {
	t.mu.Lock()
	defer t.mu.Unlock()
	return nil
}
