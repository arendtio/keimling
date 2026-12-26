package main

import (
	"net/http"
	"net/http/httptest"
	"testing"
	"time"
)

func TestStartupReadinessBlocksUntilConnectEnds(t *testing.T) {
	m := NewMCPManager()
	if !m.startupReady() {
		t.Fatal("a manager without a start pass must be ready")
	}
	m.beginStart()
	if m.startupReady() {
		t.Fatal("a running start pass must not be ready")
	}
	resumed := make(chan struct{})
	go func() {
		m.awaitStartup()
		close(resumed)
	}()
	select {
	case <-resumed:
		t.Fatal("awaitStartup returned before finishStart")
	case <-time.After(30 * time.Millisecond):
	}
	m.finishStart()
	select {
	case <-resumed:
	case <-time.After(time.Second):
		t.Fatal("awaitStartup did not resume after finishStart")
	}
	if !m.startupReady() {
		t.Fatal("a finished start pass must be ready")
	}
}

func TestWakePumpWaitsForMCPStartup(t *testing.T) {
	m := NewMCPManager()
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: &Agent{Cfg: Config{ThreadID: "main"}, MCP: m}})
	m.beginStart()
	srv.pumpAgentWakes()
	if got := srv.startupNoteText(); got != mcpStartupNote {
		t.Fatalf("startup note = %q", got)
	}
	if srv.startAgentRunWake("hi", "", "main", AgentQueueItem{}) {
		t.Fatal("a run started while MCP startup was pending")
	}
	m.finishStart()
	srv.pumpAgentWakes()
	if got := srv.startupNoteText(); got != "" {
		t.Fatalf("startup note stayed %q after ready", got)
	}
}

func TestStartupKeepsUIResponsiveAndQueuesText(t *testing.T) {
	withTempAgentHomes(t)
	ws, err := ensureWorkspaceForRoot(t.TempDir())
	if err != nil {
		t.Fatal(err)
	}
	th, _, err := createThread(ws.ID)
	if err != nil {
		t.Fatal(err)
	}
	m := NewMCPManager()
	m.beginStart()
	a := &Agent{Cfg: Config{WorkspaceID: ws.ID, ThreadID: th.ID, WatchesLive: true, Mode: "ask"}, MCP: m}
	srv := newAppServer(appServerOpts{AccessSecret: "tok", Agent: a})

	rec := httptest.NewRecorder()
	srv.Handler().ServeHTTP(rec, httptest.NewRequest(http.MethodGet, "/", nil))
	if rec.Code != http.StatusOK {
		t.Fatalf("index while starting: %d", rec.Code)
	}
	queued, err := srv.acceptAgentText("hello", "user", "message", "")
	if err != nil || !queued {
		t.Fatalf("accept during startup: queued=%v err=%v", queued, err)
	}
	items, err := peekThreadMessages(ws.ID, th.ID)
	if err != nil || len(items) != 1 || items[0].Text != "hello" {
		t.Fatalf("queue: %v %v", items, err)
	}
	if srv.threadBusy(th.ID) {
		t.Fatal("a run started while MCP startup was pending")
	}
	// Leave the background wake loop nothing to start once the start ends.
	srv.agent.Cfg.WorkspaceID = ""
	m.finishStart()
}
