package context

import (
	"context"
	"database/sql"
	"strings"
	"testing"
	"time"

	_ "github.com/glebarez/go-sqlite"
)

func TestWindow_Add(t *testing.T) {
	w := NewWindow(2)

	w.Add("id1", "content1", "file")
	if len(w.Items) != 1 {
		t.Errorf("expected 1 item, got %d", len(w.Items))
	}

	w.Add("id1", "content1-updated", "file")
	if len(w.Items) != 1 {
		t.Errorf("expected 1 item after update, got %d", len(w.Items))
	}
	if w.Items["id1"].Frequency != 2 {
		t.Errorf("expected frequency 2, got %d", w.Items["id1"].Frequency)
	}
	if w.Items["id1"].Content != "content1-updated" {
		t.Errorf("expected updated content, got %s", w.Items["id1"].Content)
	}

	w.Add("id2", "content2", "file")
	w.Add("id3", "content3", "file")

	if len(w.Items) != 2 {
		t.Errorf("expected 2 items after pruning, got %d", len(w.Items))
	}
}

func TestWindow_Pruning(t *testing.T) {
	w := NewWindow(2)

	// Add id1, then id2, then id3.
	// id1 and id2 are added. When id3 is added, one must be pruned.
	w.Add("id1", "c1", "file")
	w.Add("id2", "c2", "file")

	// Manually adjust LastUsed to ensure id1 is older and has lower score
	w.Items["id1"].LastUsed = time.Now().Add(-10 * time.Hour)
	w.Items["id2"].LastUsed = time.Now()

	w.Add("id3", "c3", "file")

	if _, exists := w.Items["id1"]; exists {
		t.Error("expected id1 to be pruned")
	}
	if _, exists := w.Items["id3"]; !exists {
		t.Error("expected id3 to exist")
	}
}

func TestWindow_Pinned(t *testing.T) {
	w := NewWindow(1)

	w.Add("pinned1", "important", "system")
	w.Items["pinned1"].Pinned = true
	w.Items["pinned1"].LastUsed = time.Now().Add(-100 * time.Hour)

	w.Add("new1", "less-important", "file")

	if _, exists := w.Items["pinned1"]; !exists {
		t.Error("pinned item was pruned")
	}
	if len(w.Items) > 1 {
		// If MaxLength is 1 and we have 1 pinned + 1 new,
		// prune() should have removed "new1"
		if _, exists := w.Items["new1"]; exists {
			t.Error("expected new1 to be pruned to respect MaxLength even with pinned items")
		}
	}
}

func TestWindow_GetContext(t *testing.T) {
	w := NewWindow(5)
	w.Add("id1", "content1", "file")
	w.Add("id2", "content2", "user")

	w.Items["id2"].Pinned = true

	ctx := w.GetContext()
	if !strings.Contains(ctx, "[user] (id2)") {
		t.Errorf("context missing id2: %s", ctx)
	}
	if !strings.Contains(ctx, "[file] (id1)") {
		t.Errorf("context missing id1: %s", ctx)
	}

	// Verify order: pinned first
	id2Pos := strings.Index(ctx, "id2")
	id1Pos := strings.Index(ctx, "id1")
	if id2Pos > id1Pos {
		t.Error("expected pinned id2 to come before id1")
	}
}

func TestMemoryRecallOmitsWindow(t *testing.T) {
	m := &Memory{Window: NewWindow(5)}
	m.AddToWindow("u1", "window-secret-prompt", "user_prompt")
	got, err := m.Recall(context.Background(), "query", t.TempDir())
	if err != nil {
		t.Fatalf("Recall error: %v", err)
	}
	if len(got) != 0 {
		t.Fatalf("expected no recall output without db/vector index, got %v", got)
	}
	for _, s := range got {
		if strings.Contains(s, "window-secret-prompt") {
			t.Fatalf("window content should not be re-injected: %v", got)
		}
	}
}

func TestClipRunes(t *testing.T) {
	got := clipRunes(strings.Repeat("x", 50), 10)
	if !strings.HasPrefix(got, strings.Repeat("x", 10)) || !strings.HasSuffix(got, "...[truncated]") {
		t.Fatalf("unexpected clip result: %q", got)
	}
	if clipRunes("short", 10) != "short" {
		t.Fatalf("short string was clipped")
	}
}

func TestMemoryRecallSkipsInternalKeys(t *testing.T) {
	db, err := sql.Open("sqlite", ":memory:")
	if err != nil {
		t.Fatal(err)
	}
	db.SetMaxOpenConns(1)
	defer db.Close()
	if _, err := db.Exec(`CREATE TABLE memory (key TEXT PRIMARY KEY, value TEXT, updated_at TIMESTAMP)`); err != nil {
		t.Fatal(err)
	}
	if _, err := db.Exec(`INSERT INTO memory (key, value) VALUES
		('prompt:1', 'prompt: fix the bug'),
		('_step_1', '_step: fix the bug'),
		('knowledge:1', 'durable fact: fix the bug')`); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := db.QueryRow("SELECT count(*) FROM memory WHERE substr(key,1,1) <> '_' AND substr(key,1,7) <> 'prompt:' AND value LIKE ?", "%fix the bug%").Scan(&n); err != nil || n != 1 {
		t.Fatalf("db sanity count=%d err=%v", n, err)
	}
	m := &Memory{db: db, Window: NewWindow(5)}
	got, err := m.Recall(context.Background(), "fix the bug", t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	joined := strings.Join(got, "\n")
	if !strings.Contains(joined, "durable fact") {
		t.Fatalf("expected durable memory, got %q", joined)
	}
	if strings.Contains(joined, "prompt: fix") || strings.Contains(joined, "_step: fix") {
		t.Fatalf("internal rows leaked into recall: %q", joined)
	}
}
