package main

import (
	"encoding/json"
	"os"
	"strings"
	"testing"
)

func jsonRaw(v any) (json.RawMessage, error) {
	b, err := json.Marshal(v)
	return b, err
}

// A restart must continue a run it killed, and must say what is uncertain.
func TestInterruptedRunResumesWithAnInspectionHint(t *testing.T) {
	ws, err := ensureGlobalWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	// The killed run left an open tool call and a run marker behind.
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	user, _ := jsonRaw(map[string]any{"role": "user", "content": "run the tests"})
	call, _ := jsonRaw(map[string]any{"type": "function_call", "name": "exec", "call_id": "c1", "arguments": `{"command":"go test"}`})
	_ = j.AppendItem(user)
	_ = j.AppendItem(call)
	_ = j.Close()
	markThreadRun(ws.ID, th.ID)

	woken := resumeInterruptedRuns(ws.ID)
	found := false
	for _, id := range woken {
		if id == th.ID {
			found = true
		}
	}
	if !found {
		t.Fatalf("the killed run was not resumed: %v", woken)
	}
	if _, err := os.Stat(threadRunMarkerPath(ws.ID, th.ID)); err == nil {
		t.Fatal("the run marker survived the resume")
	}
	item, ok, err := dequeueThreadMessage(ws.ID, th.ID)
	if err != nil || !ok {
		t.Fatalf("no wake queued: %v %v", ok, err)
	}
	if !strings.Contains(item.Text, "INTERRUPTED") || !strings.Contains(item.Text, "Inspect the live state") {
		t.Fatalf("wake does not ask for inspection: %q", item.Text)
	}
	if strings.Contains(item.Text, "repeat the command") {
		t.Fatalf("wake asks for a blind retry: %q", item.Text)
	}
}

// A marker without an unfinished task is stale and must not wake the chat.
func TestFinishedThreadDoesNotResumeAfterRestart(t *testing.T) {
	ws, err := ensureGlobalWorkspace()
	if err != nil {
		t.Fatal(err)
	}
	th, session, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	j, err := OpenJournal(session, false)
	if err != nil {
		t.Fatal(err)
	}
	user, _ := jsonRaw(map[string]any{"role": "user", "content": "say hi"})
	done, _ := jsonRaw(map[string]any{"type": "function_call", "name": "finish_task", "call_id": "c9"})
	_ = j.AppendItem(user)
	_ = j.AppendItem(done)
	_ = j.Close()
	markThreadRun(ws.ID, th.ID)

	for _, id := range resumeInterruptedRuns(ws.ID) {
		if id == th.ID {
			t.Fatal("a finished chat was resumed")
		}
	}
	if _, err := os.Stat(threadRunMarkerPath(ws.ID, th.ID)); err == nil {
		t.Fatal("the stale marker stays")
	}
}
