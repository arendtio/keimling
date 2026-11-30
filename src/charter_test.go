package main

import (
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

func TestCharterRenderAndPersist(t *testing.T) {
	dir := t.TempDir()
	session := filepath.Join(dir, "session.jsonl")
	c := &Charter{
		Version:  charterVersion,
		Goal:     "Ship charter context",
		Plan:     []CharterStep{{Step: "schema", Status: "done"}, {Step: "wire", Status: "in_progress"}},
		Position: 2,
		Findings: []string{"persist beside session"},
	}
	if err := saveCharter(session, c); err != nil {
		t.Fatal(err)
	}
	got, err := loadCharter(session)
	if err != nil {
		t.Fatal(err)
	}
	md := got.RenderMarkdown()
	if !strings.Contains(md, "Ship charter context") || !strings.Contains(md, "→ [in_progress] wire") {
		t.Fatalf("markdown: %s", md)
	}
	if _, err := os.Stat(charterPath(session)); err != nil {
		t.Fatal(err)
	}
}

func TestParseCharterJSONFence(t *testing.T) {
	raw := "```json\n{\"goal\":\"g\",\"findings\":[\"a\"],\"plan\":[],\"open_questions\":[],\"constraints\":[],\"recent\":[]}\n```"
	c, err := parseCharterJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	if c.Goal != "g" || len(c.Findings) != 1 {
		t.Fatalf("%+v", c)
	}
}

func TestModelInputSkipsArchivalLeaves(t *testing.T) {
	a := &Agent{
		Cfg:     Config{ContextLimit: 100000},
		Charter: &Charter{Version: 1, Goal: "goal"},
		History: []json.RawMessage{
			[]byte(`{"role":"user","content":"<compacted_conversation_memory>\nold\n</compacted_conversation_memory>"}`),
			[]byte(`{"role":"user","content":"hello"}`),
		},
	}
	in := a.modelInput()
	joined := ""
	for _, raw := range in {
		joined += string(raw)
	}
	if strings.Contains(joined, "compacted_conversation_memory") {
		t.Fatal("archival leaf leaked into model input")
	}
	if !strings.Contains(joined, "context_budget") || !strings.Contains(joined, "project_charter") {
		t.Fatal(joined)
	}
	if !strings.Contains(joined, "hello") {
		t.Fatal("recent user turn missing")
	}
}

func TestModelInputKeepsVolatileBlocksAtTheEnd(t *testing.T) {
	a := &Agent{
		Cfg:     Config{ContextLimit: 100000},
		Charter: &Charter{Version: 1, Goal: "goal"},
		History: []json.RawMessage{
			[]byte(`{"role":"user","content":"hello"}`),
			[]byte(`{"role":"assistant","content":"hi"}`),
		},
	}
	in := a.modelInput()
	if len(in) < 4 {
		t.Fatalf("items = %d", len(in))
	}
	// The provider caches the prefix, so the changing blocks must trail.
	charter, budget := string(in[len(in)-2]), string(in[len(in)-1])
	if !strings.Contains(charter, "project_charter") || !strings.Contains(budget, "context_budget") {
		t.Fatalf("tail = %s | %s", charter, budget)
	}
	if !strings.Contains(string(in[0]), "hello") {
		t.Fatalf("history does not start the input: %s", in[0])
	}
}

func TestVolatileContextGoesLast(t *testing.T) {
	items := []json.RawMessage{[]byte(`{"role":"user","content":"hi"}`)}
	bare := withVolatileContext(items, "  ")
	if len(bare) != 1 {
		t.Fatalf("empty block added an item: %d", len(bare))
	}
	with := withVolatileContext(items, "Credential vault: unlocked.")
	if len(with) != 2 || !strings.Contains(string(with[1]), "Credential vault") {
		t.Fatalf("volatile block: %v", with)
	}
}
