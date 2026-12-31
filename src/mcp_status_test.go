package main

import (
	"strings"
	"testing"
	"time"
)

func TestMCPStatusChangeIsReportedOnlyOnChange(t *testing.T) {
	m := NewMCPManager()
	a := &Agent{MCP: m, Cfg: Config{ThreadID: "t1"}}
	if got := a.runtimeSnapshot(); strings.Contains(got, "MCP status") {
		t.Fatalf("first snapshot must set the state silently: %q", got)
	}
	m.mu.Lock()
	m.sessions["docs"] = &mcpSession{name: "docs", status: "connected", tools: mcpToolsNamed("lookup")}
	m.mu.Unlock()
	m.rebuildIndex()
	got := a.runtimeChangeNotice()
	if !strings.Contains(got, "docs is now connected") || !strings.Contains(got, "mcp__docs__lookup") || !strings.Contains(got, "find_tools") {
		t.Fatalf("connected notice missing: %q", got)
	}
	if again := a.runtimeChangeNotice(); strings.Contains(again, "MCP status") {
		t.Fatalf("unchanged status repeated: %q", again)
	}
	m.mu.Lock()
	m.sessions["docs"].status = "error"
	m.mu.Unlock()
	m.rebuildIndex()
	if gone := a.runtimeChangeNotice(); !strings.Contains(gone, "docs is no longer connected") {
		t.Fatalf("disconnect notice missing: %q", gone)
	}
}

func TestMCPFailedServerRetriesWithBackoff(t *testing.T) {
	m := NewMCPManager()
	m.mu.Lock()
	m.sessions["x"] = &mcpSession{name: "x", status: "error"}
	m.mu.Unlock()
	m.scheduleRetry("x")
	m.mu.Lock()
	r := m.retry["x"]
	m.mu.Unlock()
	if r.Delay != mcpRetryMin || !r.Next.After(time.Now()) {
		t.Fatalf("first retry %+v", r)
	}
	if due := m.retryDue(time.Now()); len(due) != 0 {
		t.Fatalf("retry too early: %v", due)
	}
	later := time.Now().Add(mcpRetryMin + time.Second)
	if due := m.retryDue(later); len(due) != 1 || due[0] != "x" {
		t.Fatalf("retry not due: %v", due)
	}
	if due := m.retryDue(later); len(due) != 0 {
		t.Fatalf("due retry started twice: %v", due)
	}
	m.scheduleRetry("x")
	m.mu.Lock()
	r = m.retry["x"]
	m.mu.Unlock()
	if r.Delay != 2*mcpRetryMin {
		t.Fatalf("backoff %+v", r)
	}
	m.clearRetry("x")
	m.mu.Lock()
	_, ok := m.retry["x"]
	m.mu.Unlock()
	if ok {
		t.Fatal("retry not cleared")
	}
}
