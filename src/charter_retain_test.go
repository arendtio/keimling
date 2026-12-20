package main

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"sync"
	"testing"
	"time"
)

// The output filter switch controls every side-model call after a tool result,
// not only exec filtering.
func TestCharterRetentionFollowsOutputFilter(t *testing.T) {
	srv, models := replyServer(t, "finding")
	c := NewClient("k")
	c.BaseURL = srv.URL + "/v1"
	a := &Agent{
		Cfg:    Config{Mode: "yolo", Model: "side-model", SessionPath: filepath.Join(t.TempDir(), "session.jsonl")},
		Client: c,
	}
	item := Item{Type: "function_call", Name: "read_file", CallID: "c1", Arguments: `{"path":"a"}`}
	if err := a.recordToolResult(context.Background(), item, "content", "", true); err != nil {
		t.Fatal(err)
	}
	if got := models(); len(got) != 0 {
		t.Fatalf("side model called while OutputFilter is off: %v", got)
	}
	if a.Charter != nil && len(a.Charter.Findings) != 0 {
		t.Fatalf("charter changed while OutputFilter is off: %+v", a.Charter)
	}

	a.Cfg.OutputFilter = true
	if err := a.recordToolResult(context.Background(), item, "content", "", true); err != nil {
		t.Fatal(err)
	}
	if got := models(); len(got) != 1 {
		t.Fatalf("side model calls while OutputFilter is on: %v", got)
	}
	if got := a.ensureCharter().Findings; len(got) != 1 || got[0] != "finding" {
		t.Fatalf("charter findings = %v", got)
	}
}

// A parallel tool wave runs the side-model retention per call concurrently, not
// one after another while recording results.
func TestCharterRetentionRunsParallelInAWave(t *testing.T) {
	var mu sync.Mutex
	var active, maxActive, hits int
	release := make(chan struct{})
	var once sync.Once
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		hits++
		active++
		if active > maxActive {
			maxActive = active
		}
		if hits >= 3 {
			once.Do(func() { close(release) })
		}
		mu.Unlock()
		select {
		case <-release:
		case <-time.After(500 * time.Millisecond):
		}
		mu.Lock()
		active--
		mu.Unlock()
		w.Header().Set("Content-Type", "application/json")
		_ = json.NewEncoder(w).Encode(map[string]any{
			"status": "completed",
			"output": []map[string]any{{
				"type":    "message",
				"content": []map[string]any{{"type": "output_text", "text": "finding"}},
			}},
		})
	}))
	defer srv.Close()

	dir := t.TempDir()
	items := make([]Item, 0, 3)
	for i := 0; i < 3; i++ {
		p := filepath.Join(dir, "f"+string(rune('a'+i))+".txt")
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		items = append(items, Item{
			Type: "function_call", CallID: "c" + string(rune('a'+i)), Name: "read_file",
			Arguments: `{"path":` + `"` + p + `"` + `,"start_line":0,"end_line":0}`,
		})
	}
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	c := NewClient("k")
	c.BaseURL = srv.URL + "/v1"
	a := &Agent{
		Cfg:     Config{Mode: "yolo", Model: "side-model", OutputFilter: true, WorkspaceRoot: dir},
		Client:  c,
		Journal: j,
	}
	a.History = j.History
	start := time.Now()
	if err := a.runFunctionCalls(context.Background(), "read", nil, items); err != nil {
		t.Fatal(err)
	}
	mu.Lock()
	gotMax, gotHits := maxActive, hits
	mu.Unlock()
	if gotMax < 2 {
		t.Fatalf("side model calls ran sequentially (max active %d, hits %d)", gotMax, gotHits)
	}
	if elapsed := time.Since(start); elapsed > time.Second {
		t.Fatalf("wave took %v; side-model calls did not overlap", elapsed)
	}
	if got := len(a.ensureCharter().Findings); got != 3 {
		t.Fatalf("charter findings = %d, want 3", got)
	}
}
