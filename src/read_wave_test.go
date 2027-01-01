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
//
// The guard is the fsync count, not a wall-clock upper bound: the journal
// amortises its fsync to at most one per journalSyncInterval (session.go
// syncLocked), so over a wave that lasts `elapsed` the count can never exceed
// 1 + elapsed/journalSyncInterval, however slow the disk or the machine is
// (load only makes elapsed larger, which raises the bound). A journal that
// fsyncs every row needs 100 fsyncs and would have to run for 99 intervals
// before that count is allowed.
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
	elapsed := time.Since(start)
	if got := len(j.History); got != 100 {
		t.Fatalf("recorded %d results, want 100", got)
	}
	if journalSyncInterval <= 0 {
		t.Fatalf("journal sync interval is %v: every row would fsync the transcript", journalSyncInterval)
	}
	j.mu.Lock()
	syncs := j.syncs
	j.mu.Unlock()
	// One fsync may start the wave, then one more per full interval of elapsed
	// time; anything beyond that means the journal fsynced per row.
	maxSyncs := 1 + int(elapsed/journalSyncInterval)
	if syncs > maxSyncs {
		t.Fatalf("100 reads (%v) issued %d journal fsyncs, want at most %d (one per %v)",
			elapsed, syncs, maxSyncs, journalSyncInterval)
	}
	t.Logf("100 reads in %v: %d journal fsync(s) of at most %d allowed", elapsed, syncs, maxSyncs)
}
