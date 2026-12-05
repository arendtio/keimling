package main

import (
	"bufio"
	"context"
	"fmt"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
)

func TestRunStopsAfterRepeatedEmptyRounds(t *testing.T) {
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
	if calls != emptyRoundLimit+1 {
		t.Fatalf("calls=%d, want %d", calls, emptyRoundLimit+1)
	}
}
