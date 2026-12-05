package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

// A run that gets neither text nor a tool call ends there. An open plan is no
// reason to keep asking the model, and no user line is invented to restart it.
func TestRunEndsOnARoundWithoutTextOrToolCall(t *testing.T) {
	calls := 0
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":""}]}],"usage":{"input_tokens":10,"output_tokens":0}}`)
	}))
	defer srv.Close()
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	a := &Agent{Client: c, Journal: j, History: j.History,
		Cfg:  Config{Mode: "yolo", Model: "m", ContextLimit: 100000, MaxSteps: 50},
		Plan: []PlanStep{{Step: "look", Status: "in_progress"}},
	}
	a.TaskActive = true
	if err := a.Run(context.Background(), "go", bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	if calls != 1 {
		t.Fatalf("calls=%d, want 1: an empty round was retried", calls)
	}
	for _, raw := range a.History {
		var x struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &x) != nil || x.Role != "user" {
			continue
		}
		if strings.Contains(x.Content, "Continue the current plan") {
			t.Fatalf("the run injected a continue turn: %q", x.Content)
		}
	}
}
