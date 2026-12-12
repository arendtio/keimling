package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// Reading many files is where the per-call cost shows: the model asks for one
// file per turn, so every answer is recorded into an ever longer transcript.
// Recording must not walk the whole history, or the cost grows with the chat.
func TestManyReadFileCallsStayCheapOnALongChat(t *testing.T) {
	dir := t.TempDir()
	files := make([]string, 0, 100)
	for i := 0; i < 100; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(p, []byte("x\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		files = append(files, p)
	}
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	// A chat that has been running for a while: 3000 items of a realistic size.
	for i := 0; i < 3000; i++ {
		if err := j.AppendItem(mustRaw(map[string]any{
			"type": "message", "role": "user",
			"content": fmt.Sprintf("%s %d", strings.Repeat("wort ", 200), i),
		})); err != nil {
			t.Fatal(err)
		}
	}
	a := &Agent{
		Cfg:     Config{Mode: "yolo", WorkspaceRoot: dir, ContextLimit: 1000000, Model: "m"},
		Journal: j, History: j.History,
		Emit: func(kind, text string) {},
	}
	start := time.Now()
	for i, p := range files {
		item := Item{
			Type: "function_call", CallID: fmt.Sprintf("c%d", i), Name: "read_file",
			Arguments: fmt.Sprintf(`{"path":%q,"start_line":0,"end_line":0}`, p),
		}
		if err := a.runFunctionCalls(context.Background(), "read it", nil, []Item{item}); err != nil {
			t.Fatal(err)
		}
	}
	took := time.Since(start)
	t.Logf("100 read_file calls on a 3000-item chat: %v (%v per call)", took, took/100)
	if took > 2*time.Second {
		t.Fatalf("100 read_file calls took %v", took)
	}
}
