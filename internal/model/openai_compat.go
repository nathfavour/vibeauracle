package model

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/url"
	"sort"
	"strconv"
	"strings"
)

func init() {
	Register(ProviderBYOK, func(config map[string]string) (Provider, error) {
		p, err := NewBYOKProvider(config["api_key"], config["model"], compatEndpoint(config))
		if err != nil {
			return nil, err
		}
		p.maxTokens = parsePositiveInt(config["max_tokens"])
		return p, nil
	})
	Register(ProviderOpenRouter, func(config map[string]string) (Provider, error) {
		p, err := NewOpenRouterProvider(config["api_key"], config["model"], compatEndpoint(config))
		if err != nil {
			return nil, err
		}
		p.maxTokens = parsePositiveInt(config["max_tokens"])
		return p, nil
	})
}

func parsePositiveInt(raw string) int {
	n, err := strconv.Atoi(strings.TrimSpace(raw))
	if err != nil || n <= 0 {
		return 0
	}
	return n
}

func compatEndpoint(config map[string]string) string {
	if config == nil {
		return ""
	}
	if v := strings.TrimSpace(config["base_url"]); v != "" {
		return v
	}
	return strings.TrimSpace(config["endpoint"])
}

// OpenAICompatibleProvider talks to any OpenAI-compatible chat completions API.
type OpenAICompatibleProvider struct {
	name      string
	apiKey    string
	baseURL   string
	modelName string
	maxTokens int

	usageCB func(Usage)
	onDelta func(string)
	onDone  func(string)
}

// NewBYOKProvider creates a generic bring-your-own-key provider.
func NewBYOKProvider(apiKey, modelName, baseURL string) (*OpenAICompatibleProvider, error) {
	return newCompatProvider(ProviderBYOK, apiKey, modelName, baseURL, DefaultBYOKEndpoint, DefaultBYOKModel)
}

// NewOpenRouterProvider creates a provider configured for OpenRouter.
func NewOpenRouterProvider(apiKey, modelName, baseURL string) (*OpenAICompatibleProvider, error) {
	return newCompatProvider(ProviderOpenRouter, apiKey, modelName, baseURL, DefaultOpenRouterEndpoint, DefaultOpenRouterModel)
}

func newCompatProvider(name, apiKey, modelName, baseURL, defaultEndpoint, defaultModel string) (*OpenAICompatibleProvider, error) {
	modelName = strings.TrimSpace(modelName)
	if modelName == "" {
		modelName = defaultModel
	}
	baseURL = strings.TrimSpace(baseURL)
	if baseURL == "" {
		baseURL = defaultEndpoint
	}
	normalized, err := normalizeBaseURL(baseURL)
	if err != nil {
		return nil, fmt.Errorf("%s endpoint: %w", name, err)
	}
	return &OpenAICompatibleProvider{
		name:      name,
		apiKey:    strings.TrimSpace(apiKey),
		baseURL:   normalized,
		modelName: modelName,
	}, nil
}

func normalizeBaseURL(raw string) (string, error) {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return "", fmt.Errorf("empty endpoint")
	}
	if !strings.Contains(raw, "://") {
		if strings.HasPrefix(raw, "localhost") || strings.HasPrefix(raw, "127.") || strings.HasPrefix(raw, "[::1]") {
			raw = "http://" + raw
		} else {
			raw = "https://" + raw
		}
	}
	u, err := url.Parse(raw)
	if err != nil || u.Host == "" {
		return "", fmt.Errorf("invalid endpoint %q", raw)
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return "", fmt.Errorf("unsupported scheme %q", u.Scheme)
	}
	path := strings.TrimRight(u.Path, "/")
	if !strings.HasSuffix(path, "/v1") && !strings.Contains(path, "/v1/") {
		path += "/v1"
	}
	u.Path = path
	u.RawPath = ""
	u.RawQuery = ""
	u.Fragment = ""
	return strings.TrimRight(u.String(), "/"), nil
}

func (p *OpenAICompatibleProvider) Name() string { return p.name }

func (p *OpenAICompatibleProvider) SetUsageCallback(cb func(Usage)) { p.usageCB = cb }

func (p *OpenAICompatibleProvider) SetStreamCallbacks(onDelta func(string), onDone func(string)) {
	p.onDelta = onDelta
	p.onDone = onDone
}

func (p *OpenAICompatibleProvider) ensureKey() error {
	if p.name == ProviderOpenRouter && p.apiKey == "" {
		return fmt.Errorf("openrouter API key not configured; run 'vibeaura auth openrouter <key>'")
	}
	return nil
}

func (p *OpenAICompatibleProvider) applyHeaders(req *http.Request) {
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json")
	if p.apiKey != "" {
		req.Header.Set("Authorization", "Bearer "+p.apiKey)
	}
	if p.name == ProviderOpenRouter {
		req.Header.Set("HTTP-Referer", "https://github.com/nathfavour/vibeauracle")
		req.Header.Set("X-Title", "VibeAuracle")
	}
}

type usagePayload struct {
	PromptTokens     int `json:"prompt_tokens"`
	CompletionTokens int `json:"completion_tokens"`
	TotalTokens      int `json:"total_tokens"`
}

func (u *usagePayload) usage() Usage {
	if u == nil {
		return Usage{}
	}
	total := u.TotalTokens
	if total == 0 {
		total = u.PromptTokens + u.CompletionTokens
	}
	return Usage{
		InputTokens:  u.PromptTokens,
		OutputTokens: u.CompletionTokens,
		TotalTokens:  total,
	}
}

type compatMessage struct {
	Role    string `json:"role"`
	Content string `json:"content"`
}

type compatStreamOptions struct {
	IncludeUsage bool `json:"include_usage"`
}

type compatRequest struct {
	Model         string               `json:"model"`
	Messages      []compatMessage      `json:"messages"`
	Stream        bool                 `json:"stream,omitempty"`
	StreamOptions *compatStreamOptions `json:"stream_options,omitempty"`
	MaxTokens     int                  `json:"max_tokens,omitempty"`
}

type compatResponse struct {
	Choices []struct {
		Message struct {
			Content string `json:"content"`
		} `json:"message"`
		Delta struct {
			Content   string `json:"content"`
			Reasoning string `json:"reasoning"`
		} `json:"delta"`
	} `json:"choices"`
	Usage *usagePayload `json:"usage"`
	Error *compatError  `json:"error"`
}

type compatError struct {
	Message string `json:"message"`
}

func (p *OpenAICompatibleProvider) Generate(ctx context.Context, prompt string) (GeneratedResponse, error) {
	if err := p.ensureKey(); err != nil {
		return GeneratedResponse{}, err
	}

	stream := p.onDelta != nil
	reqPayload := compatRequest{
		Model:     p.modelName,
		Messages:  []compatMessage{{Role: "user", Content: prompt}},
		Stream:    stream,
		MaxTokens: p.maxTokens,
	}
	if stream {
		reqPayload.StreamOptions = &compatStreamOptions{IncludeUsage: true}
	}
	payload, err := json.Marshal(reqPayload)
	if err != nil {
		return GeneratedResponse{}, fmt.Errorf("%s generate: %w", p.name, err)
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/chat/completions", bytes.NewReader(payload))
	if err != nil {
		return GeneratedResponse{}, fmt.Errorf("%s generate: %w", p.name, err)
	}
	p.applyHeaders(req)

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return GeneratedResponse{}, fmt.Errorf("%s generate: %w", p.name, err)
	}
	defer resp.Body.Close()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return GeneratedResponse{}, p.apiError("generate", resp)
	}

	var result GeneratedResponse
	if stream {
		result, err = p.readStream(resp.Body)
	} else {
		result, err = p.readChat(resp.Body)
	}
	if err != nil {
		return GeneratedResponse{}, fmt.Errorf("%s generate: %w", p.name, err)
	}

	if p.usageCB != nil {
		p.usageCB(result.Usage)
	}
	if p.onDone != nil {
		p.onDone(result.Content)
	}
	return result, nil
}

func (p *OpenAICompatibleProvider) readChat(body io.Reader) (GeneratedResponse, error) {
	var data compatResponse
	if err := json.NewDecoder(body).Decode(&data); err != nil {
		return GeneratedResponse{}, err
	}
	if data.Error != nil && data.Error.Message != "" {
		return GeneratedResponse{}, fmt.Errorf("%s", data.Error.Message)
	}
	if len(data.Choices) == 0 {
		return GeneratedResponse{}, fmt.Errorf("no choices returned")
	}
	return GeneratedResponse{
		Content: data.Choices[0].Message.Content,
		Usage:   data.Usage.usage(),
	}, nil
}

func (p *OpenAICompatibleProvider) readStream(body io.Reader) (GeneratedResponse, error) {
	scanner := bufio.NewScanner(body)
	scanner.Buffer(make([]byte, 0, 64*1024), 1024*1024)

	var content strings.Builder
	var reasoning strings.Builder
	var usage Usage

	for scanner.Scan() {
		line := strings.TrimSpace(scanner.Text())
		if !strings.HasPrefix(line, "data:") {
			continue
		}
		data := strings.TrimSpace(strings.TrimPrefix(line, "data:"))
		if data == "" {
			continue
		}
		if data == "[DONE]" {
			break
		}
		var chunk compatResponse
		if err := json.Unmarshal([]byte(data), &chunk); err != nil {
			continue
		}
		if chunk.Error != nil && chunk.Error.Message != "" {
			return GeneratedResponse{}, fmt.Errorf("%s", chunk.Error.Message)
		}
		if chunk.Usage != nil {
			usage = chunk.Usage.usage()
		}
		if len(chunk.Choices) == 0 {
			continue
		}
		delta := chunk.Choices[0].Delta
		if delta.Reasoning != "" {
			reasoning.WriteString(delta.Reasoning)
		}
		if delta.Content != "" {
			content.WriteString(delta.Content)
			if p.onDelta != nil {
				p.onDelta(delta.Content)
			}
		}
	}
	if err := scanner.Err(); err != nil {
		return GeneratedResponse{}, err
	}
	return GeneratedResponse{
		Content:   content.String(),
		Reasoning: reasoning.String(),
		Usage:     usage,
	}, nil
}

func (p *OpenAICompatibleProvider) ListModels(ctx context.Context) ([]string, error) {
	if err := p.ensureKey(); err != nil {
		return nil, err
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, p.baseURL+"/models", nil)
	if err != nil {
		return nil, fmt.Errorf("%s list models: %w", p.name, err)
	}
	p.applyHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s list models: %w", p.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.apiError("list models", resp)
	}
	var data struct {
		Data []struct {
			ID string `json:"id"`
		} `json:"data"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("%s list models: %w", p.name, err)
	}
	models := make([]string, 0, len(data.Data))
	for _, m := range data.Data {
		if m.ID != "" {
			models = append(models, m.ID)
		}
	}
	sort.Strings(models)
	return models, nil
}

func (p *OpenAICompatibleProvider) Embed(ctx context.Context, texts []string) ([][]float32, error) {
	if err := p.ensureKey(); err != nil {
		return nil, err
	}
	payload, err := json.Marshal(map[string]any{
		"model": p.modelName,
		"input": texts,
	})
	if err != nil {
		return nil, fmt.Errorf("%s embed: %w", p.name, err)
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, p.baseURL+"/embeddings", bytes.NewReader(payload))
	if err != nil {
		return nil, fmt.Errorf("%s embed: %w", p.name, err)
	}
	p.applyHeaders(req)
	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		return nil, fmt.Errorf("%s embed: %w", p.name, err)
	}
	defer resp.Body.Close()
	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, p.apiError("embed", resp)
	}
	var data struct {
		Data []struct {
			Embedding []float32 `json:"embedding"`
			Index     int       `json:"index"`
		} `json:"data"`
		Error *compatError `json:"error"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&data); err != nil {
		return nil, fmt.Errorf("%s embed: %w", p.name, err)
	}
	if data.Error != nil && data.Error.Message != "" {
		return nil, fmt.Errorf("%s embed: %s", p.name, data.Error.Message)
	}
	sort.SliceStable(data.Data, func(i, j int) bool {
		return data.Data[i].Index < data.Data[j].Index
	})
	result := make([][]float32, len(data.Data))
	for i, d := range data.Data {
		result[i] = d.Embedding
	}
	return result, nil
}

// APIError is returned when a provider responds with a non-2xx status.
type APIError struct {
	Provider   string
	Operation  string
	StatusCode int
	Message    string
}

func (e *APIError) Error() string {
	return fmt.Sprintf("%s %s failed (HTTP %d): %s", e.Provider, e.Operation, e.StatusCode, e.Message)
}

func (e *APIError) Retryable() bool {
	switch e.StatusCode {
	case http.StatusRequestTimeout, http.StatusTooManyRequests:
		return true
	}
	return e.StatusCode >= 500
}

// IsRetryable reports whether an error is worth retrying without risking
// repeated charges or auth failures.
func IsRetryable(err error) bool {
	if err == nil {
		return false
	}
	var apiErr *APIError
	if errors.As(err, &apiErr) {
		return apiErr.Retryable()
	}
	return !errors.Is(err, context.Canceled) && !errors.Is(err, context.DeadlineExceeded)
}

func (p *OpenAICompatibleProvider) apiError(op string, resp *http.Response) error {
	body, _ := io.ReadAll(io.LimitReader(resp.Body, 8<<10))
	var parsed struct {
		Error compatError `json:"error"`
	}
	msg := ""
	if json.Unmarshal(body, &parsed) == nil && parsed.Error.Message != "" {
		msg = parsed.Error.Message
	}
	if msg == "" {
		msg = strings.TrimSpace(string(body))
	}
	if msg == "" {
		msg = resp.Status
	}
	return &APIError{
		Provider:   p.name,
		Operation:  op,
		StatusCode: resp.StatusCode,
		Message:    msg,
	}
}
