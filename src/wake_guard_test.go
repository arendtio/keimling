package main

import (
	"context"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestAutoDeniedResultNamesReason(t *testing.T) {
	if got := autoDeniedResult("touches ssh"); got != "DENIED (auto mode): touches ssh" {
		t.Fatalf("got %q", got)
	}
	if got := autoDeniedResult("  "); got != "DENIED (auto mode): auto mode refused this call" {
		t.Fatalf("empty reason got %q", got)
	}
}

func TestThreadMessageWakeIsRequeuedAfterFailedRun(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueThreadMessage(ws.ID, th.ID, "please handle", "user", "thread"); err != nil {
		t.Fatal(err)
	}
	s := &appServer{}
	item, ok, err := dequeueThreadMessage(ws.ID, th.ID)
	if err != nil || !ok {
		t.Fatalf("%+v %v", item, err)
	}
	s.settleThreadWake(ws.ID, th.ID, item, false)
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 || items[0].Text != "please handle" || items[0].Attempts != 1 {
		t.Fatalf("failed run should requeue message wake: %+v %v", items, err)
	}
	// A plain message has no watch to drop; repeated failures keep it queued.
	for i := 0; i < wakeThreadRetryLimit+1; i++ {
		item, ok, err = dequeueThreadMessage(ws.ID, th.ID)
		if err != nil || !ok {
			t.Fatalf("retry %d: %+v %v", i, item, err)
		}
		s.settleThreadWake(ws.ID, th.ID, item, false)
	}
	items, err = peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 || items[0].Text != "please handle" {
		t.Fatalf("message wake was dropped after retries: %+v %v", items, err)
	}
}

func TestAgentWakeLoopStopsWhenSessionCloses(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	a := &Agent{
		Cfg:        Config{AgentInstanceID: inst.ID, WorkspaceID: ws.ID, ThreadID: "main"},
		SessionCtx: ctx,
		MCP:        NewMCPManager(),
	}
	s := &appServer{
		agent:       a,
		runs:        map[string]*Run{},
		peerWoken:   map[string]bool{},
		peerPending: map[string][]pendingPeer{},
		approvals:   map[string]map[string]any{},
	}
	done := make(chan struct{})
	go func() {
		s.agentWakeLoop()
		close(done)
	}()
	cancel()
	select {
	case <-done:
	case <-time.After(3 * time.Second):
		t.Fatal("agent wake loop kept running after its session closed")
	}
}

func TestHostWorkerEvictionKeepsQueuedWakes(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	recipe, err := createAgentRecipe("Worker", "Work.")
	if err != nil {
		t.Fatal(err)
	}
	inst, err := createAgentInstance(recipe, ws.ID, "Worker")
	if err != nil {
		t.Fatal(err)
	}
	if err := enqueueAgentMessage(inst.ID, "queued text", "user", "message"); err != nil {
		t.Fatal(err)
	}
	h := &Host{workers: map[string]*hostWorker{}}
	handler := http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {})
	base := time.Now().Add(-time.Hour)
	for i := 0; i < maxCachedWorkers+2; i++ {
		key := "old-" + string(rune('a'+i))
		h.workers[key] = &hostWorker{Key: key, Handler: handler, lastUsed: base.Add(time.Duration(i) * time.Second)}
	}
	queued := &hostWorker{
		Key: agentWorkerKey(inst.ID), Handler: handler, lastUsed: base.Add(-time.Minute),
		Agent: &Agent{Cfg: Config{AgentInstanceID: inst.ID}},
	}
	h.workers[queued.Key] = queued
	h.evictIdleWorkers()
	if _, ok := h.workers[queued.Key]; !ok {
		t.Fatal("worker with a queued wake was evicted")
	}
	if !strings.HasPrefix(queued.Key, "agent:") {
		t.Fatalf("unexpected key %q", queued.Key)
	}
}

func TestClosedWorkerRejectsNewWakes(t *testing.T) {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()
	s := &appServer{agent: &Agent{Cfg: Config{AgentInstanceID: "agent-closed", WorkspaceID: "ws"}, SessionCtx: ctx, Client: &Client{}}}
	if s.startAgentRunWake("hello", "ws", "main", AgentQueueItem{Text: "hello"}) {
		t.Fatal("closed worker should not start a wake run")
	}
	if err := s.startForkedRunWake("main", "hello", "ws", AgentQueueItem{Text: "hello"}); err == nil || !strings.Contains(err.Error(), "closed") {
		t.Fatalf("closed worker should reject a forked run: %v", err)
	}
}
