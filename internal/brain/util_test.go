package brain

import (
	"fmt"
	"strings"
	"testing"

	"github.com/nathfavour/vibeauracle/tooling"
)

func TestRenderRecentHistoryBounds(t *testing.T) {
	var threads []*tooling.Thread
	for i := 0; i < 10; i++ {
		threads = append(threads, &tooling.Thread{
			ID:       fmt.Sprintf("t%d", i),
			Prompt:   fmt.Sprintf("prompt-%d %s", i, strings.Repeat("p", 4000)),
			Response: fmt.Sprintf("response-%d %s", i, strings.Repeat("r", 8000)),
		})
	}
	got := renderRecentHistory(threads, 5, 6000, 500, 1500)
	if got == "" {
		t.Fatal("expected history output")
	}
	if len(got) > 6500 {
		t.Fatalf("history length %d exceeds bound", len(got))
	}
	if !strings.Contains(got, "prompt-9") {
		t.Fatalf("newest prompt missing from history")
	}
	if strings.Contains(got, "prompt-0") || strings.Contains(got, "response-0") {
		t.Fatalf("oldest thread should be dropped")
	}
	if strings.Contains(got, strings.Repeat("r", 2000)) {
		t.Fatalf("response was not truncated")
	}
}
