package main

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"
)

// A wave of read_file calls is one of the cheapest things a run does: the files
// are small and read side by side. This scenario keeps that true — it caught a
// journal that fsynced every row, which made 100 reads take most of a second
// while the reads themselves took two milliseconds.
func TestReadWaveOfAHundredFilesStaysFast(t *testing.T) {
	dir := t.TempDir()
	items := make([]Item, 0, 100)
	for i := 0; i < 100; i++ {
		p := filepath.Join(dir, fmt.Sprintf("f%03d.txt", i))
		if err := os.WriteFile(p, []byte("x"), 0o600); err != nil {
			t.Fatal(err)
		}
		items = append(items, Item{
			Type: "function_call", CallID: fmt.Sprintf("call-%03d", i), Name: "read_file",
			Arguments: fmt.Sprintf(`{"path":%q,"start_line":0,"end_line":0}`, p),
		})
	}
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	defer j.Close()
	a := &Agent{Cfg: Config{Mode: "yolo", WorkspaceRoot: dir}, Journal: j, History: j.History}

	start := time.Now()
	if err := a.runFunctionCalls(context.Background(), "read them", nil, items); err != nil {
		t.Fatal(err)
	}
	if took := time.Since(start); took > 400*time.Millisecond {
		t.Fatalf("100 reads took %v; the reads alone are a few milliseconds", took)
	}
	if got := len(j.History); got != 100 {
		t.Fatalf("recorded %d results, want 100", got)
	}
}
