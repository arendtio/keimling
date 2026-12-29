package main

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"testing"
	"time"
)

// A wake queued while a run is working joins the transcript after the current
// model round, so the following request sees it without waiting for idle.
func TestRunInjectsQueuedWakeAfterNextModelRound(t *testing.T) {
	calls := 0
	var bodies []string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		bodies = append(bodies, string(raw))
		if calls == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"job_status","call_id":"c1","arguments":"{\"job_id\":\"\",\"wait_seconds\":0}"}],"usage":{"input_tokens":10,"output_tokens":3}}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":12,"output_tokens":4}}`)
	}))
	defer srv.Close()
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	a := &Agent{
		Client: c, Journal: j, History: j.History,
		Cfg: Config{Mode: "yolo", Model: "m", ContextLimit: 100000, MaxSteps: 50},
	}
	takes := 0
	const wake = "[Watch]\njob_id=job-1 state=exited\n\nBackground job job-1 finished."
	a.TakeWakes = func() []string {
		takes++
		if takes == 2 {
			return []string{wake}
		}
		return nil
	}
	if err := a.Run(context.Background(), "start a job", bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	if calls != 2 {
		t.Fatalf("calls=%d, want 2", calls)
	}
	if takes != 2 {
		t.Fatalf("TakeWakes called %d times, want once per model round (2)", takes)
	}
	if len(bodies) != 2 || !strings.Contains(bodies[1], "job_id=job-1 state=exited") {
		t.Fatalf("second model request did not see the wake: %q", bodies)
	}
	found := 0
	for _, raw := range a.History {
		var x struct {
			Role    string `json:"role"`
			Content string `json:"content"`
		}
		if json.Unmarshal(raw, &x) != nil {
			continue
		}
		if x.Role == "user" && x.Content == wake {
			found++
		}
	}
	if found != 1 {
		t.Fatalf("wake in history %d times, want 1", found)
	}
}

// Without a queued wake the round boundary stays a no-op: the tool round runs
// and the follow-up request carries no wake.
func TestRunWithoutQueuedWakeHasNoInjectedMessage(t *testing.T) {
	calls := 0
	var lastBody string
	srv := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls++
		raw, _ := io.ReadAll(r.Body)
		lastBody = string(raw)
		if calls == 1 {
			fmt.Fprint(w, `{"status":"completed","output":[{"type":"function_call","name":"job_status","call_id":"c1","arguments":"{\"job_id\":\"\",\"wait_seconds\":0}"}],"usage":{"input_tokens":10,"output_tokens":3}}`)
			return
		}
		fmt.Fprint(w, `{"status":"completed","output":[{"type":"message","role":"assistant","content":[{"type":"output_text","text":"done"}]}],"usage":{"input_tokens":12,"output_tokens":4}}`)
	}))
	defer srv.Close()
	j, err := OpenJournal(filepath.Join(t.TempDir(), "session.jsonl"), false)
	if err != nil {
		t.Fatal(err)
	}
	c := NewClient("")
	c.BaseURL = srv.URL
	c.HTTP = srv.Client()
	a := &Agent{
		Client: c, Journal: j, History: j.History,
		Cfg: Config{Mode: "yolo", Model: "m", ContextLimit: 100000, MaxSteps: 50},
	}
	// A wake offered only before the first round is not a wake that arrived
	// while the run worked; the follow-up request stays clean.
	takes := 0
	a.TakeWakes = func() []string {
		takes++
		if takes == 1 {
			return []string{"[Watch]\nfirst-round only"}
		}
		return nil
	}
	if err := a.Run(context.Background(), "start a job", bufio.NewReader(strings.NewReader(""))); err != nil {
		t.Fatal(err)
	}
	if calls != 2 || takes != 2 {
		t.Fatalf("calls=%d takes=%d", calls, takes)
	}
	if strings.Count(lastBody, "first-round only") != 1 {
		// It was injected before the first request and carried over once; the
		// boundary must not add a second copy.
		t.Fatalf("unexpected copies of the earlier wake: %q", lastBody)
	}
}

// takeActiveWakes drains a running chat's queue, drops a fired one-shot watch,
// and leaves other watches alone.
func TestTakeActiveWakesDrainsThreadQueueAndDropsTimeWatch(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	path := threadWatchesPath(ws.ID, th.ID)
	fired := AgentWatch{ID: "watch-fired", Message: "fired", FireAt: time.Now().Add(-time.Minute), FiredAt: time.Now()}
	keep := AgentWatch{ID: "watch-keep", Message: "keep", FireAt: time.Now().Add(time.Hour)}
	for _, w := range []AgentWatch{fired, keep} {
		if err := addAgentWatch(path, w); err != nil {
			t.Fatal(err)
		}
	}
	if err := enqueueThreadItem(ws.ID, th.ID, AgentQueueItem{Text: "job_id=job-1 state=exited\ncommand=true", From: "job", Kind: "watch"}); err != nil {
		t.Fatal(err)
	}
	if err := enqueueThreadWake(ws.ID, th.ID, "time body", fired.ID, 0); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true}}
	// No newAppServer here: its wake loop would drain the same queue in the
	// background and turn this ordering check into a race.
	s := &appServer{hub: newEventHub()}
	texts := s.takeActiveWakes(a)
	if len(texts) != 2 {
		t.Fatalf("texts=%q", texts)
	}
	if !strings.HasPrefix(texts[0], "[Watch]\njob_id=job-1 state=exited") || !strings.HasPrefix(texts[1], "[Watch]\ntime body") {
		t.Fatalf("texts=%q", texts)
	}
	if left, err := peekThreadMessages(ws.ID, th.ID); err != nil || len(left) != 0 {
		t.Fatalf("queue left: %+v %v", left, err)
	}
	watches, err := readWatches(path)
	if err != nil {
		t.Fatal(err)
	}
	if len(watches) != 1 || watches[0].ID != keep.ID {
		t.Fatalf("watches left: %+v", watches)
	}
}

// An agent instance whose wakes are held keeps its queue untouched.
func TestTakeActiveWakesHonoursHeldInstance(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Q", "q")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Q1")
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueAgentMessage(inst.ID, "hello", "peer-1", "peer"); err != nil {
		t.Fatal(err)
	}
	if err := setAgentWakesHeld(inst.ID, true); err != nil {
		t.Fatal(err)
	}
	a := &Agent{Cfg: Config{AgentInstanceID: inst.ID}}
	s := newAppServer(appServerOpts{})
	if texts := s.takeActiveWakes(a); len(texts) != 0 {
		t.Fatalf("held instance injected: %q", texts)
	}
	items, err := dequeueAgentMessages(inst.ID)
	if err != nil || len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("held queue changed: %+v %v", items, err)
	}
}
