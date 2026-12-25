package main

import (
	"encoding/json"
	"fmt"
	"strings"
	"testing"
	"time"
)

func benchmarkSessionHistory(turns int) []json.RawMessage {
	history := make([]json.RawMessage, 0, turns*4)
	for i := 0; i < turns; i++ {
		callID := fmt.Sprintf("c%d", i)
		user, _ := json.Marshal(map[string]any{"role": "user", "content": fmt.Sprintf("please inspect file %d", i)})
		call, _ := json.Marshal(map[string]any{
			"type": "function_call", "name": "exec", "call_id": callID,
			"arguments": `{"command":"echo hi"}`,
		})
		out, _ := json.Marshal(map[string]any{
			"type": "function_call_output", "call_id": callID, "output": "ok\n",
		})
		answer, _ := json.Marshal(map[string]any{
			"type": "message",
			"content": []any{map[string]any{
				"type": "output_text", "text": fmt.Sprintf("result %d", i),
			}},
		})
		history = append(history, user, call, out, answer)
	}
	return history
}

func BenchmarkSessionMessages(b *testing.B) {
	history := benchmarkSessionHistory(150)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		msgs := sessionMessages(history, 120)
		if len(msgs) != 120 {
			b.Fatalf("got %d messages", len(msgs))
		}
	}
}

func BenchmarkDataLangExtractFilter(b *testing.B) {
	var stdout strings.Builder
	for i := 0; i < 200; i++ {
		fmt.Fprintf(&stdout, "PID %d CPU %.1f%%\n", 100+i, float64(i%100)/10)
	}
	program := `return extract(input.stdout, pattern"""PID {pid:int} CPU {cpu:decimal}%""") | filter(.cpu > 5)`
	vars := map[string]any{"stdout": stdout.String(), "stderr": "", "exit_code": 0}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		value, err := runDataLang(program, vars, time.Second)
		if err != nil {
			b.Fatal(err)
		}
		if rows, ok := value.([]any); !ok || len(rows) == 0 {
			b.Fatalf("unexpected result: %#v", value)
		}
	}
}

func BenchmarkSessionViewCacheHit(b *testing.B) {
	path := "/tmp/bench-session-view-cache"
	build := func() sessionViewCacheEntry { return sessionViewCacheEntry{} }
	cachedSessionView(path, 600, build)
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		entry := cachedSessionView(path, 600, build)
		if entry.total != 0 {
			b.Fatalf("unexpected entry: %#v", entry)
		}
	}
}

func BenchmarkAgentListCacheHit(b *testing.B) {
	b.Setenv("XDG_DATA_HOME", b.TempDir())
	meta := AgentInstanceMeta{ID: newAgentInstanceID(), Name: "Bench", RecipeID: "r", CurrentWorkspace: "ws"}
	if err := writeAgentInstanceMeta(meta); err != nil {
		b.Fatal(err)
	}
	if list, err := listAgentInstances(); err != nil || len(list) != 1 {
		b.Fatalf("warmup: %#v %v", list, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if list, err := listAgentInstances(); err != nil || len(list) != 1 {
			b.Fatalf("got %#v err=%v", list, err)
		}
	}
}

func BenchmarkThreadListCacheHit(b *testing.B) {
	b.Setenv("XDG_DATA_HOME", b.TempDir())
	ws, err := ensureWorkspaceForRoot(b.TempDir())
	if err != nil {
		b.Fatal(err)
	}
	if _, _, err := createThread(ws.ID); err != nil {
		b.Fatal(err)
	}
	if list, err := listThreads(ws.ID); err != nil || len(list) != 1 {
		b.Fatalf("warmup: %#v %v", list, err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		if list, err := listThreads(ws.ID); err != nil || len(list) != 1 {
			b.Fatalf("got %#v err=%v", list, err)
		}
	}
}

func BenchmarkParseModelCatalog(b *testing.B) {
	rows := make([]map[string]any, 400)
	for i := range rows {
		rows[i] = map[string]any{
			"id":             fmt.Sprintf("provider/model-%d", i),
			"name":           fmt.Sprintf("Model %d", i),
			"context_length": 128000,
			"pricing": map[string]any{
				"prompt":     "0.000001",
				"completion": "0.000002",
			},
		}
	}
	payload, err := json.Marshal(map[string]any{"data": rows})
	if err != nil {
		b.Fatal(err)
	}
	b.ReportAllocs()
	b.ResetTimer()
	for i := 0; i < b.N; i++ {
		models, err := parseModelCatalog(payload)
		if err != nil || len(models) != len(rows) {
			b.Fatalf("got %d models, err=%v", len(models), err)
		}
	}
}
