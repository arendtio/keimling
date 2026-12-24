package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

// TestSearchHistoryScopeWorkspace: scope=workspace reads another chat of the
// same workspace, the default stays inside this chat.
func TestSearchHistoryScopeWorkspace(t *testing.T) {
	t.Setenv("XDG_DATA_HOME", t.TempDir())
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	_, here, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	old, oldSession, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := writeThreadMeta(ws.ID, ThreadMeta{ID: old.ID, Title: "Piers"}); err != nil {
		t.Fatal(err)
	}
	user, _ := json.Marshal(map[string]any{"role": "user", "content": "gate PIER-CODE-77 belongs to pier seven"})
	row, _ := json.Marshal(map[string]any{"type": "item", "item": json.RawMessage(user)})
	if err := os.WriteFile(oldSession, append(row, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}

	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, SessionPath: here}}
	if got := a.searchHistory(`{"query":"PIER-CODE-77"}`); strings.Contains(got, "PIER-CODE-77") {
		t.Fatalf("chat scope leaked into another chat: %s", got)
	}
	got := a.searchHistory(`{"query":"PIER-CODE-77","scope":"workspace"}`)
	if !strings.Contains(got, "chat:") || !strings.Contains(got, "PIER-CODE-77") {
		t.Fatalf("workspace scope missed the other chat: %s", got)
	}

	// The unprompted pointer is a note: it names the chat, and it opens no
	// chapter and no resumable task.
	j, err := OpenJournal(here, false)
	if err != nil {
		t.Fatal(err)
	}
	a.Journal = j
	seen := map[string]bool{}
	a.recallHints("wo liegt das gate PIER-CODE-77", seen)
	a.recallHints("wo liegt das gate PIER-CODE-77", seen)
	a.recallHints("[Watch]\nwo liegt das gate PIER-CODE-77", map[string]bool{})
	if err := j.Close(); err != nil {
		t.Fatal(err)
	}
	events, err := originalEvents(here)
	if err != nil {
		t.Fatal(err)
	}
	if len(events) != 1 || !strings.Contains(string(events[0]), "[RECALL") || !strings.Contains(string(events[0]), "Piers") {
		t.Fatalf("expected one recall note, got %d events", len(events))
	}
	if !strings.Contains(string(events[0]), "not a wake event") {
		t.Fatalf("recall note lacks wake disclaimer: %s", events[0])
	}
	normalized, err := normalizeResponseInput(events)
	if err != nil || len(normalized) != 1 || !strings.Contains(string(normalized[0]), `"role":"developer"`) {
		t.Fatalf("recall note did not replay as developer: %v %s", err, normalized)
	}
	if task, ok := pendingTask(here); ok {
		t.Fatalf("recall note became a task: %q", task)
	}
	// The note is the harness speaking, not the user typing.
	msgs := sessionMessages(events, 10)
	if len(msgs) != 1 || msgs[0].Role != "system" {
		t.Fatalf("recall note shown as %#v", msgs)
	}
}
