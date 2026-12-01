package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

const journalRowUser = `{"type":"item","item":{"role":"user","content":%q}}` + "\n"

func writeJournal(t *testing.T, path string, texts ...string) {
	t.Helper()
	f, err := os.OpenFile(path, os.O_CREATE|os.O_APPEND|os.O_WRONLY, 0600)
	if err != nil {
		t.Fatal(err)
	}
	defer f.Close()
	for _, text := range texts {
		if _, err := f.WriteString(strings.NewReplacer().Replace(sprintfRow(text))); err != nil {
			t.Fatal(err)
		}
	}
}

func sprintfRow(text string) string {
	b, _ := json.Marshal(text)
	return strings.Replace(string(journalRowUser), "%q", string(b), 1)
}

// A journal that grows must be re-read, not served from the parse cache.
func TestReadJournalRowsSeesAppendedRows(t *testing.T) {
	path := filepath.Join(t.TempDir(), "session.jsonl")
	writeJournal(t, path, "a")
	rows, err := readJournalRows(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 1 {
		t.Fatalf("rows after first write = %d, want 1", len(rows))
	}
	writeJournal(t, path, "b")
	rows, err = readJournalRows(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(rows) != 2 {
		t.Fatalf("rows after append = %d, want 2 (cache must follow size)", len(rows))
	}
	if rows[1].Line != 2 || rows[1].Type != "item" {
		t.Fatalf("second row = %+v, want item on line 2", rows[1])
	}
}

// The memoized context estimate must follow the history, not a stale value.
func TestContextEstimateFollowsHistory(t *testing.T) {
	a := &Agent{History: []json.RawMessage{json.RawMessage(`{"role":"user","content":"hi"}`)}}
	small := a.rawModelContextEstimate()
	a.History = append(a.History, json.RawMessage(
		`{"type":"message","content":[{"type":"output_text","text":"`+strings.Repeat("x", 4000)+`"}]}`))
	big := a.rawModelContextEstimate()
	if big <= small {
		t.Fatalf("estimate after a 4 KB item = %d, before = %d; want growth", big, small)
	}
}
