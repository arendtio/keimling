package main

import (
	"context"
	"encoding/json"
	"strings"
	"testing"
	"time"
)

// A DataLang answer is a JSON envelope; the condition must see its value.
func TestWatchCheckBodyUnwrapsTheEnvelopeValue(t *testing.T) {
	if got := watchCheckBody(`{"ref":"r2","type":"bool","value":true}`); got != "true" {
		t.Fatalf("envelope value: %q", got)
	}
	if got := watchCheckBody("hi\nref: r1"); got != "hi" {
		t.Fatalf("plain held text: %q", got)
	}
	if got := watchCheckBody("line\n"); got != "line" {
		t.Fatalf("plain text: %q", got)
	}
}

// The delivered text is the value itself, not the ref envelope.
func TestDeliverBodyReturnsTheValueBehindTheRef(t *testing.T) {
	a := &Agent{}
	held, err := a.toolResults().hold("text", "payload", strings.Repeat("x", 5000))
	if err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(held, `"ref"`) {
		t.Fatalf("a large display should be an envelope: %q", held)
	}
	if got := a.deliverBody(held); got != "payload" {
		t.Fatalf("deliver: %q", got)
	}
}

// exec keeps the payload, data_processing decides, and only a matching check
// wakes with the payload rather than with the condition's own result.
func TestWatchConditionWakesWithTheKeptStep(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Waker", "Wake.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor("").setRecipeTools(recipe.ID, []string{"create_watch", "list_watches", "cancel_watch", "exec"}); err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Waker-1")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	execArgs := `{"command":"printf hi","timeout_seconds":5,"interactive":false,"raw_output":true,"output_focus":""}`
	code := `{"code":"return length(input) > 0"}`
	req, _ := json.Marshal(map[string]any{
		"when":      "every 1s",
		"message":   "saw",
		"condition": "equals",
		"value":     "true",
		"steps": []map[string]any{
			{"name": "exec", "arguments": execArgs, "keep": true},
			{"name": "data_processing", "arguments": code},
		},
		"source": "", "path": "", "command": "",
	})
	if got := a.createWatch(string(req)); !strings.Contains(got, "interval") {
		t.Fatal(got)
	}
	list, err := readAgentAlarms(inst.ID)
	if err != nil || len(list) != 1 || !list[0].Steps[0].Keep {
		t.Fatalf("%+v %v", list, err)
	}
	list[0].FireAt = time.Now().Add(-time.Second)
	if err := writeAgentAlarms(inst.ID, list); err != nil {
		t.Fatal(err)
	}
	a.runDueIntervalWatches(context.Background(), time.Now())
	queued, err := dequeueAgentMessages(inst.ID)
	if err != nil || len(queued) != 1 {
		t.Fatalf("%+v %v", queued, err)
	}
	if !strings.Contains(queued[0].Text, "hi") || strings.Contains(queued[0].Text, `"ref"`) {
		t.Fatalf("the kept step is delivered: %q", queued[0].Text)
	}
}

// A false condition does not queue anything and still records the value.
func TestWatchConditionDoesNotWakeOnFalse(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Waker", "Wake.")
	if err != nil {
		t.Fatal(err)
	}
	if _, err := scopeFor("").setRecipeTools(recipe.ID, []string{"create_watch", "list_watches", "cancel_watch", "exec"}); err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Waker-1")
	if err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	execArgs := `{"command":"printf x","timeout_seconds":5,"interactive":false,"raw_output":true,"output_focus":""}`
	code := `{"code":"return false"}`
	req, _ := json.Marshal(map[string]any{
		"when":      "every 1s",
		"message":   "saw",
		"condition": "equals",
		"value":     "true",
		"steps": []map[string]any{
			{"name": "exec", "arguments": execArgs, "keep": true},
			{"name": "data_processing", "arguments": code},
		},
		"source": "", "path": "", "command": "",
	})
	if got := a.createWatch(string(req)); !strings.Contains(got, "interval") {
		t.Fatal(got)
	}
	list, err := readAgentAlarms(inst.ID)
	if err != nil || len(list) != 1 {
		t.Fatalf("%+v %v", list, err)
	}
	list[0].FireAt = time.Now().Add(-time.Second)
	if err := writeAgentAlarms(inst.ID, list); err != nil {
		t.Fatal(err)
	}
	a.runDueIntervalWatches(context.Background(), time.Now())
	queued, err := dequeueAgentMessages(inst.ID)
	if err != nil || len(queued) != 0 {
		t.Fatalf("a false check must not wake: %+v %v", queued, err)
	}
}
