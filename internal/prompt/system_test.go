package prompt

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"unicode/utf8"

	"github.com/nathfavour/vibeauracle/model"
	"github.com/nathfavour/vibeauracle/sys"
)

type memStub struct{}

func (m *memStub) Store(key string, value string) error { return nil }

func (m *memStub) Recall(ctx context.Context, query string, rootPath string) ([]string, error) {

	return []string{"previous hint"}, nil

}

func (m *memStub) SyncProject(ctx context.Context, rootPath string) error { return nil }

func (m *memStub) DiscoverProjectRules(rootPath string) string { return "" }

func (m *memStub) SaveProjectKnowledge(ctx sys.ProjectContext) error { return nil }

func (m *memStub) GetProjectKnowledge(rootPath string) (*sys.ProjectContext, error) {

	return nil, nil

}

type modelStub struct{ calls int }

func (m *modelStub) Generate(ctx context.Context, prompt string) (string, model.Usage, error) {
	m.calls++
	return "{}", model.Usage{}, nil
}

func (m *modelStub) SetStreamCallbacks(onDelta func(string), onDone func(string)) {}

func TestBuild_ClassifiesAsk(t *testing.T) {
	cfg := sys.Config{}
	cfg.Prompt.Mode = "auto"
	cfg.Prompt.LearningEnabled = true

	s := New(&cfg, &memStub{}, &NoopRecommender{}, &modelStub{})
	env, _, err := s.Build(context.Background(), "why does this happen?", sys.Snapshot{WorkingDir: "/tmp"}, "", "")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if env.Intent != IntentAsk {
		t.Fatalf("got intent %q, want %q", env.Intent, IntentAsk)
	}
	if env.Prompt == "" {
		t.Fatal("expected prompt to be non-empty")
	}
}

type bloatedMemory struct {
	recallText     string
	rulesText      string
	knowledgeCalls int
	syncCalls      int
}

func (m *bloatedMemory) Store(key string, value string) error { return nil }
func (m *bloatedMemory) Recall(ctx context.Context, query string, rootPath string) ([]string, error) {
	return []string{m.recallText}, nil
}
func (m *bloatedMemory) SyncProject(ctx context.Context, rootPath string) error {
	m.syncCalls++
	return nil
}
func (m *bloatedMemory) DiscoverProjectRules(rootPath string) string { return m.rulesText }
func (m *bloatedMemory) SaveProjectKnowledge(ctx sys.ProjectContext) error {
	return nil
}
func (m *bloatedMemory) GetProjectKnowledge(rootPath string) (*sys.ProjectContext, error) {
	m.knowledgeCalls++
	return nil, nil
}

func TestBuildBoundsInjectedContext(t *testing.T) {
	wd := t.TempDir()
	if err := os.MkdirAll(filepath.Join(wd, ".github", "agents"), 0o755); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(filepath.Join(wd, ".github", "agents", "big.md"), []byte(strings.Repeat("A", 20000)), 0o644); err != nil {
		t.Fatal(err)
	}
	mem := &bloatedMemory{
		recallText: strings.Repeat("C", 20000),
		rulesText:  strings.Repeat("B", 20000),
	}
	cfg := sys.Config{}
	cfg.Prompt.Mode = "auto"
	cfg.Prompt.LearningEnabled = true
	cfg.Model.Provider = "byok"

	s := New(&cfg, mem, &NoopRecommender{}, &modelStub{})
	env, _, err := s.Build(context.Background(), "fix this bug", sys.Snapshot{WorkingDir: wd}, "", "")
	if err != nil {
		t.Fatalf("Build failed: %v", err)
	}
	if n := utf8.RuneCountInString(env.Prompt); n > 11000 {
		t.Fatalf("prompt length %d exceeds bounded context budget", n)
	}
	if !strings.Contains(env.Prompt, "...[truncated]") {
		t.Fatalf("expected truncated marker in prompt")
	}
	if strings.Contains(env.Prompt, strings.Repeat("A", 5000)) ||
		strings.Contains(env.Prompt, strings.Repeat("B", 5000)) ||
		strings.Contains(env.Prompt, strings.Repeat("C", 5000)) {
		t.Fatalf("unbounded context leaked into prompt")
	}
}

func TestPerceiveProjectSkipsRemoteProviders(t *testing.T) {
	wd := t.TempDir()
	mem := &bloatedMemory{}
	model := &modelStub{}
	cfg := sys.Config{}
	cfg.Model.Provider = "byok"

	s := New(&cfg, mem, &NoopRecommender{}, model)
	s.perceiveProject(context.Background(), wd)
	if mem.knowledgeCalls != 0 || model.calls != 0 || mem.syncCalls != 0 {
		t.Fatalf("remote provider triggered background indexing: knowledge=%d model=%d sync=%d",
			mem.knowledgeCalls, model.calls, mem.syncCalls)
	}
}

func TestParseModelResponse_CodeFence(t *testing.T) {
	raw := "hello\n```go\nfmt.Println(\"x\")\n```\nbye"
	parsed := ParseModelResponse(raw)
	if len(parsed.Parts) != 3 {
		t.Fatalf("got %d parts, want 3", len(parsed.Parts))
	}
	if parsed.Parts[1].Type != PartCode || parsed.Parts[1].Lang != "go" {
		t.Fatalf("expected middle part to be go code")
	}
}
