package model

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"
)

func TestSupportedProvidersRegistered(t *testing.T) {
	for _, name := range SupportedProviders() {
		p, err := GetProvider(name, map[string]string{"api_key": "test"})
		if err != nil {
			t.Fatalf("provider %s not registered: %v", name, err)
		}
		if p.Name() == "" {
			t.Fatalf("provider %s returned empty name", name)
		}
	}
	for _, legacy := range []string{"github-copilot", "github-models", "copilot-sdk", "gemini-cli", "unknown"} {
		if _, err := GetProvider(legacy, nil); err == nil {
			t.Fatalf("legacy provider %s should not be registered", legacy)
		}
	}
	if NormalizeProvider("openai") != ProviderBYOK {
		t.Fatalf("openai alias should normalize to byok")
	}
}

func TestBYOKGenerateListAndEmbed(t *testing.T) {
	var seenAuth string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		seenAuth = r.Header.Get("Authorization")
		switch r.URL.Path {
		case "/v1/chat/completions":
			var req compatRequest
			if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
				t.Errorf("decode request: %v", err)
			}
			if req.Model != DefaultBYOKModel || len(req.Messages) != 1 || req.Messages[0].Content != "hello" {
				t.Errorf("unexpected request: %+v", req)
			}
			w.Header().Set("Content-Type", "application/json")
			_, _ = w.Write([]byte(`{"choices":[{"message":{"role":"assistant","content":"hi there"}}],"usage":{"prompt_tokens":3,"completion_tokens":2,"total_tokens":5}}`))
		case "/v1/models":
			_, _ = w.Write([]byte(`{"data":[{"id":"zeta"},{"id":"alpha"}]}`))
		case "/v1/embeddings":
			_, _ = w.Write([]byte(`{"data":[{"embedding":[0.5,0.25],"index":0}]}`))
		default:
			http.NotFound(w, r)
		}
	}))
	defer srv.Close()

	p, err := NewBYOKProvider("test-key", "", srv.URL)
	if err != nil {
		t.Fatal(err)
	}
	if p.Name() != ProviderBYOK {
		t.Fatalf("name = %q", p.Name())
	}
	var usage Usage
	p.SetUsageCallback(func(u Usage) { usage = u })
	resp, err := p.Generate(context.Background(), "hello")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "hi there" || usage.TotalTokens != 5 {
		t.Fatalf("resp=%+v usage=%+v", resp, usage)
	}
	if seenAuth != "Bearer test-key" {
		t.Fatalf("auth header = %q", seenAuth)
	}
	models, err := p.ListModels(context.Background())
	if err != nil {
		t.Fatal(err)
	}
	if !reflect.DeepEqual(models, []string{"alpha", "zeta"}) {
		t.Fatalf("models = %v", models)
	}
	vecs, err := p.Embed(context.Background(), []string{"hello"})
	if err != nil {
		t.Fatal(err)
	}
	if len(vecs) != 1 || !reflect.DeepEqual(vecs[0], []float32{0.5, 0.25}) {
		t.Fatalf("vecs = %v", vecs)
	}
}

func TestOpenRouterStreaming(t *testing.T) {
	var headers http.Header
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		headers = r.Header.Clone()
		if r.URL.Path != "/api/v1/chat/completions" {
			t.Errorf("path = %q", r.URL.Path)
		}
		var req compatRequest
		if err := json.NewDecoder(r.Body).Decode(&req); err != nil {
			t.Errorf("decode request: %v", err)
		}
		if req.Model != "deepseek/deepseek-chat" || !req.Stream {
			t.Errorf("unexpected request: %+v", req)
		}
		if req.StreamOptions == nil || !req.StreamOptions.IncludeUsage {
			t.Errorf("stream_options must request usage: %+v", req.StreamOptions)
		}
		w.Header().Set("Content-Type", "text/event-stream")
		flusher, _ := w.(http.Flusher)
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"reasoning\":\"thinking\"}}]}\n\n")
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"hello \"}}]}\n\n")
		if flusher != nil {
			flusher.Flush()
		}
		_, _ = fmt.Fprint(w, "data: {\"choices\":[{\"delta\":{\"content\":\"world\"}}],\"usage\":{\"prompt_tokens\":4,\"completion_tokens\":2,\"total_tokens\":6}}\n\n")
		_, _ = fmt.Fprint(w, "data: [DONE]\n\n")
	}))
	defer srv.Close()

	p, err := GetProvider(ProviderOpenRouter, map[string]string{
		"api_key":  "or-key",
		"model":    "deepseek/deepseek-chat",
		"endpoint": srv.URL + "/api/v1",
	})
	if err != nil {
		t.Fatal(err)
	}
	var deltas []string
	var done string
	p.SetStreamCallbacks(func(d string) { deltas = append(deltas, d) }, func(full string) { done = full })

	resp, err := p.Generate(context.Background(), "hi")
	if err != nil {
		t.Fatal(err)
	}
	if resp.Content != "hello world" || resp.Reasoning != "thinking" || resp.Usage.TotalTokens != 6 {
		t.Fatalf("resp = %+v", resp)
	}
	if !reflect.DeepEqual(deltas, []string{"hello ", "world"}) || done != "hello world" {
		t.Fatalf("deltas=%v done=%q", deltas, done)
	}
	if headers.Get("HTTP-Referer") == "" || headers.Get("X-Title") != "VibeAuracle" {
		t.Fatalf("missing OpenRouter headers: %v", headers)
	}
}

func TestOpenRouterRequiresKey(t *testing.T) {
	p, err := NewOpenRouterProvider("", "", "")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Generate(context.Background(), "hi"); err == nil {
		t.Fatal("expected missing key error")
	}
}

func TestCompatMaxTokensFromConfig(t *testing.T) {
	var seen compatRequest
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		_ = json.NewDecoder(r.Body).Decode(&seen)
		w.Header().Set("Content-Type", "application/json")
		_, _ = w.Write([]byte(`{"choices":[{"message":{"content":"ok"}}]}`))
	}))
	defer srv.Close()

	p, err := GetProvider(ProviderBYOK, map[string]string{
		"api_key":    "key",
		"model":      "m",
		"endpoint":   srv.URL,
		"max_tokens": "1024",
	})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := p.Generate(context.Background(), "hi"); err != nil {
		t.Fatal(err)
	}
	if seen.MaxTokens != 1024 {
		t.Fatalf("max_tokens = %d, want 1024", seen.MaxTokens)
	}
}

func TestIsRetryable(t *testing.T) {
	cases := []struct {
		err  error
		want bool
	}{
		{&APIError{StatusCode: 429}, true},
		{&APIError{StatusCode: 500}, true},
		{&APIError{StatusCode: 503}, true},
		{&APIError{StatusCode: 408}, true},
		{&APIError{StatusCode: 400}, false},
		{&APIError{StatusCode: 401}, false},
		{&APIError{StatusCode: 403}, false},
		{&APIError{StatusCode: 404}, false},
		{fmt.Errorf("wrapped: %w", &APIError{StatusCode: 400}), false},
		{context.Canceled, false},
		{fmt.Errorf("network blip"), true},
	}
	for _, tc := range cases {
		if got := IsRetryable(tc.err); got != tc.want {
			t.Errorf("IsRetryable(%v) = %v, want %v", tc.err, got, tc.want)
		}
	}
}
